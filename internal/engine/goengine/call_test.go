//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"context"
	"sync"
	"testing"

	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/internal/testing/require"
	"github.com/tetratelabs/wazero/internal/wasm"
	"github.com/tetratelabs/wazero/internal/wasmruntime"
)

// Exercise the call ABI directly so the race detector can check nested
// callbacks and scratch reuse without requiring a race-enabled Go plugin.
func TestEngineCallScratch(t *testing.T) {
	ctx := t.Context()
	sig := wasm.FunctionType{Params: []wasm.ValueType{wasm.ValueTypeI64}, Results: []wasm.ValueType{wasm.ValueTypeI64}}
	sig.CacheNumInUint64()
	src := &wasm.Module{
		TypeSection: []wasm.FunctionType{sig}, FunctionSection: []wasm.Index{0, 0},
		CodeSection: make([]wasm.Code, 2),
	}
	m := &moduleEngine{instance: &wasm.ModuleInstance{Source: src}, functions: make([]function, 2)}
	export := m.NewFunction(0).(*exportedFunction)

	// An inner invocation can suspend the outer one. Both need private
	// parameters, locals and callback frames on this same exported handle.
	m.functions[0] = function{owner: m, typ: &sig, compiledFunction: compiledFunction{
		slots: 3, resultBase: 2, native: func(frame []uint64, callback func(uint32, uint64, uint32)) {
			if frame[1] != 0 {
				panic("stale local")
			}
			frame[1], frame[2] = 1, frame[0]
			callback(uint32(wasm.OpcodeCall), 1, 2)
			frame[2] += frame[0]
		},
	}}
	m.functions[1] = function{owner: m, typ: &sig, index: 1, host: api.GoFunc(func(ctx context.Context, stack []uint64) {
		if stack[0] == 0 {
			panic(wasmruntime.ErrRuntimeUnreachable)
		}
		if stack[0] > 1 {
			stack[0] = 1
			if err := export.CallWithStack(ctx, stack); err != nil {
				panic(err)
			}
		}
	})}

	_, err := export.Call(ctx, 0)
	require.ErrorIs(t, err, wasmruntime.ErrRuntimeUnreachable)
	checkSpare := func() {
		c := export.spare.Load()
		require.NotNil(t, c)
		require.Nil(t, c.ctx)
		require.Nil(t, c.root)
		require.Zero(t, len(c.frames))
		for _, frame := range c.frames[:cap(c.frames)] {
			require.Nil(t, frame.target)
		}
	}
	checkSpare()

	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			for range 32 {
				value := uint64(i + 2)
				stack := []uint64{value}
				if err := export.CallWithStack(ctx, stack); err != nil || stack[0] != value+2 {
					t.Errorf("re-entry with %d returned %v, %v", value, stack, err)
					return
				}
			}
		})
	}
	wg.Wait()
	checkSpare()

	// Large frames remain valid while running, but are dropped on return.
	m.functions[0].slots = 4097
	_, err = export.Call(ctx, 1)
	require.NoError(t, err)
	require.Nil(t, export.spare.Load())
}
