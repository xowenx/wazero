//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"

	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/internal/testing/require"
	"github.com/tetratelabs/wazero/internal/wasm"
	"github.com/tetratelabs/wazero/internal/wasmruntime"
)

func TestEngineCacheHandles(t *testing.T) {
	count, bytes := processPlugins.usage()
	ctx := t.Context()
	e := NewEngine(ctx, api.CoreFeaturesV2, nil)
	// Empty modules need no compiler. Give all handles the same module ID.
	m := &wasm.Module{}
	_, err := e.NewModuleEngine(m, &wasm.ModuleInstance{})
	require.Error(t, err)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.ErrorIs(t, e.CompileModule(canceled, m, nil, false), context.Canceled)
	require.NoError(t, e.CompileModule(ctx, m, []experimental.FunctionListener{nil}, false))

	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			peer := &wasm.Module{}
			if err := e.CompileModule(ctx, peer, nil, false); err != nil {
				t.Error(err)
			}
			e.DeleteCompiledModule(peer)
			e.DeleteCompiledModule(peer) // must not release another handle
		})
	}
	wg.Wait()

	listener := experimental.FunctionListenerFunc(func(context.Context, api.Module, api.FunctionDefinition, []uint64, experimental.StackIterator) {})
	err = e.CompileModule(ctx, m, []experimental.FunctionListener{listener}, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "listener")
	require.Equal(t, uint32(1), e.CompiledModuleCount())
	_, err = e.NewModuleEngine(m, &wasm.ModuleInstance{Source: m})
	require.NoError(t, err)
	e.DeleteCompiledModule(m)
	require.Zero(t, e.CompiledModuleCount())

	require.NoError(t, e.CompileModule(ctx, m, nil, false))
	require.NoError(t, e.Close())
	require.Zero(t, e.CompiledModuleCount())
	require.ErrorIs(t, e.CompileModule(ctx, m, nil, false), errClosed)
	checkUsage(t, &processPlugins, count, bytes)
}

func TestEngineReExportHost(t *testing.T) {
	count, bytes := processPlugins.usage()
	ctx := t.Context()
	e := NewEngine(ctx, api.CoreFeaturesV2, nil)
	defer e.Close()
	hostErr := errors.New("host failure")
	caller := &wasm.ModuleInstance{ModuleName: "caller"}
	h := api.GoModuleFunc(func(gotCtx context.Context, gotModule api.Module, stack []uint64) {
		require.Same(t, caller, gotModule)
		require.True(t, ctx == gotCtx)
		require.Equal(t, 2, len(stack))
		if stack[0] == 0 {
			panic(hostErr)
		}
		require.Equal(t, uint64(42), stack[0])
		stack[0], stack[1] = math.MaxUint64, math.MaxUint64
	})
	m, err := wasm.NewHostModule("host", []string{"test"}, map[string]*wasm.HostFunc{
		"test": {
			ExportName: "test", ParamTypes: []wasm.ValueType{wasm.ValueTypeI32},
			ResultTypes: []wasm.ValueType{wasm.ValueTypeI32, wasm.ValueTypeI64},
			Code:        wasm.Code{GoFunc: h},
		},
	}, api.CoreFeaturesV2)
	require.NoError(t, err)
	require.NoError(t, m.Validate(api.CoreFeaturesV2))
	require.NoError(t, e.CompileModule(ctx, m, nil, false))
	host, err := e.NewModuleEngine(m, &wasm.ModuleInstance{Source: m})
	require.NoError(t, err)
	guest := &wasm.Module{TypeSection: m.TypeSection, ImportFunctionCount: 1,
		ImportSection: []wasm.Import{{Type: wasm.ExternTypeFunc, Module: "host", Name: "test"}}}
	caller.Source = guest
	require.NoError(t, guest.Validate(api.CoreFeaturesV2))
	require.NoError(t, e.CompileModule(ctx, guest, nil, false))
	caller.Engine, err = e.NewModuleEngine(guest, caller)
	require.NoError(t, err)
	caller.Engine.ResolveImportedFunction(0, 0, 0, host)
	f := caller.Engine.NewFunction(0)
	e.DeleteCompiledModule(m)
	e.DeleteCompiledModule(guest)
	require.Zero(t, e.CompiledModuleCount())

	_, err = f.Call(ctx, 0)
	require.ErrorIs(t, err, hostErr)
	require.Contains(t, err.Error(), "host.test(i32) (i32,i64)")
	require.Error(t, f.CallWithStack(ctx, []uint64{42}))
	stack := []uint64{1<<32 | 42, 0, 99}
	require.NoError(t, f.CallWithStack(ctx, stack))
	require.Equal(t, []uint64{math.MaxUint32, math.MaxUint64, 99}, stack)
	checkUsage(t, &processPlugins, count, bytes)
}

func TestMemoryAccessChecksBeforeStore(t *testing.T) {
	mem := &wasm.MemoryInstance{Buffer: []byte{1, 2, 3, 4}}
	for _, tc := range []struct {
		op           byte
		addr, offset uint64
	}{
		{wasm.OpcodeI32Store8, 1, math.MaxUint32},
		{wasm.OpcodeI64Store16, 3, 0},
		{wasm.OpcodeI32Store, math.MaxUint32, 1},
		{wasm.OpcodeI64Store, 0, 0},
	} {
		err := require.CapturePanic(func() {
			memoryAccess(mem, tc.op, tc.offset, []uint64{tc.addr, 0})
		})
		require.ErrorIs(t, err, wasmruntime.ErrRuntimeOutOfBoundsMemoryAccess)
		require.Equal(t, []byte{1, 2, 3, 4}, mem.Buffer)
	}
}
