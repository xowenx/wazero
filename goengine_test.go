//go:build wazero_goengine && linux && amd64 && cgo

package wazero_test

import (
	"context"
	_ "embed"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/internal/testing/binaryencoding"
	"github.com/tetratelabs/wazero/internal/testing/require"
	"github.com/tetratelabs/wazero/internal/wasm"
	"github.com/tetratelabs/wazero/internal/wasmruntime"
)

var (
	//go:embed testdata/goengine/semantics.wasm
	goEngineSemantics []byte
	//go:embed testdata/goengine/relay.wasm
	goEngineRelay []byte
	//go:embed testdata/goengine/spin.wasm
	goEngineSpin []byte
	//go:embed testdata/fac.wasm
	goEngineFactorial []byte
)

type goEngineConfig struct {
	name string
	cfg  wazero.RuntimeConfig
}

func goEngineConfigs() []goEngineConfig {
	return []goEngineConfig{
		{"interpreter", wazero.NewRuntimeConfigInterpreter()},
		{"wazevo", wazero.NewRuntimeConfigCompiler()},
		{"goengine", wazero.NewRuntimeConfigGoCompiler()},
	}
}

func TestGoEngineSemantics(t *testing.T) {
	for _, engine := range goEngineConfigs() {
		t.Run(engine.name, func(t *testing.T) {
			type key struct{}
			ctx := context.WithValue(t.Context(), key{}, 1)
			r := wazero.NewRuntimeWithConfig(t.Context(), engine.cfg)
			defer r.Close(ctx)

			// Both callbacks must observe the context of this particular call.
			// Even when the entry point is in the relay, the caller of write is a.
			var callers []string
			inc := api.GoFunc(func(ctx context.Context, stack []uint64) {
				stack[0] += uint64(ctx.Value(key{}).(int))
			})
			write := api.GoModuleFunc(func(ctx context.Context, m api.Module, stack []uint64) {
				callers = append(callers, m.Name())
				if !m.Memory().WriteUint64Le(64, stack[0]) {
					panic("missing caller memory")
				}
				stack[1] = uint64(ctx.Value(key{}).(int))
			})
			i64 := []api.ValueType{api.ValueTypeI64}
			_, err := r.NewHostModuleBuilder("host").
				NewFunctionBuilder().WithGoFunction(inc, i64, i64).Export("inc").
				NewFunctionBuilder().WithGoModuleFunction(write, i64, []api.ValueType{api.ValueTypeI64, api.ValueTypeI32}).Export("write").
				Instantiate(t.Context())
			require.NoError(t, err)

			compiled, err := r.CompileModule(t.Context(), goEngineSemantics)
			require.NoError(t, err)
			a, err := r.InstantiateModule(t.Context(), compiled, wazero.NewModuleConfig().WithName("a"))
			require.NoError(t, err)
			b, err := r.InstantiateModule(t.Context(), compiled, wazero.NewModuleConfig().WithName("b"))
			require.NoError(t, err)
			require.NoError(t, compiled.Close(ctx)) // Both instances must remain callable.
			relay, err := r.Instantiate(t.Context(), goEngineRelay)
			require.NoError(t, err)

			call := func(m api.Module, name string, args ...uint64) []uint64 {
				t.Helper()
				got, err := m.ExportedFunction(name).Call(ctx, args...)
				require.NoError(t, err, "%s%v", name, args)
				return got
			}
			require.Equal(t, uint64(41), a.ExportedGlobal("counter").Get()) // start function
			require.Equal(t, []uint64{46, 1, 46, 46}, call(relay, "relay"))
			require.Equal(t, []uint64{47, 1}, call(relay, "reexport", 0))
			require.Equal(t, []string{"a", "a"}, callers)
			require.Equal(t, uint64(47), a.ExportedGlobal("counter").Get())
			require.Equal(t, uint64(41), b.ExportedGlobal("counter").Get())
			require.Equal(t, []uint64{0}, call(b, "load", 62))

			require.Equal(t, []uint64{0}, call(a, "triangle", 0))
			require.Equal(t, []uint64{55}, call(a, "triangle", 10))
			require.Equal(t, []uint64{3628800}, call(a, "fac", 10))
			require.Equal(t, []uint64{10, 50}, call(a, "pair", 0))
			require.Equal(t, []uint64{20, 30}, call(a, "pair", 2))
			for i, want := range []uint64{7, 5, 1} {
				require.Equal(t, []uint64{want}, call(a, "switch", uint64(i)))
			}
			require.Equal(t, []uint64{1}, call(a, "switch", math.MaxUint32))
			require.Equal(t, []uint64{math.MaxUint64}, call(a, "choose", 0))
			require.Equal(t, []uint64{1 << 63}, call(a, "choose", 42))

			require.Equal(t, []uint64{70}, call(a, "maybe", 0, 1))
			require.Equal(t, []uint64{71}, call(a, "maybe", 1, 1))
			require.Equal(t, []uint64{math.MaxUint64}, call(a, "maybe", 1, 0))

			pair := a.ExportedFunction("pair")
			_, err = pair.Call(ctx)
			require.Error(t, err)
			require.Error(t, pair.CallWithStack(ctx, []uint64{1}))
			stack := []uint64{1, 0, 99}
			require.NoError(t, pair.CallWithStack(ctx, stack))
			require.Equal(t, []uint64{20, 30, 99}, stack)

			require.Equal(t, []uint64{
				0xffffff81, 0x81, 0xffff8281, 0x8281, 0x84838281,
				0xffffffffffffff81, 0x81, 0xffffffffffff8281, 0x8281,
				0xffffffff84838281, 0x84838281, 0x8887868584838281,
			}, call(a, "loads"))
			call(a, "stores", 0x04030201, 0x1817161514131211)
			bytes, ok := a.Memory().Read(13, 22)
			require.True(t, ok)
			require.Equal(t, []byte{
				1, 1, 2, 1, 2, 3, 4,
				0x11, 0x11, 0x12, 0x11, 0x12, 0x13, 0x14,
				0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18,
			}, bytes)

			// The load/store functions add offset 2. Neither the effective
			// address nor the last byte may wrap around the wasm32 limit.
			const last = 65536 - 8 - 2
			call(a, "store", last, 123)
			load := a.ExportedFunction("load")
			for _, address := range []uint64{last + 1, math.MaxUint32} {
				_, err = load.Call(ctx, address)
				require.ErrorIs(t, err, wasmruntime.ErrRuntimeOutOfBoundsMemoryAccess)
				_, err = a.ExportedFunction("store").Call(ctx, address, 0)
				require.ErrorIs(t, err, wasmruntime.ErrRuntimeOutOfBoundsMemoryAccess)
			}
			got, err := load.Call(ctx, last)
			require.NoError(t, err)
			require.Equal(t, []uint64{123}, got)
			require.Equal(t, []uint64{1, 2}, call(a, "grow", 1))
			require.Equal(t, []uint64{math.MaxUint32, 2}, call(a, "grow", 1))
			require.Equal(t, []uint64{0}, call(a, "load", 65536))
			require.Equal(t, []uint64{1, 1}, call(b, "grow", 0))

			_, err = a.ExportedFunction("trap").Call(ctx)
			require.ErrorIs(t, err, wasmruntime.ErrRuntimeUnreachable)
			// wazevo grows a large native stack before reporting exhaustion.
			if !testing.Short() || engine.name != "wazevo" {
				_, err = a.ExportedFunction("dive").Call(ctx)
				require.ErrorIs(t, err, wasmruntime.ErrRuntimeStackOverflow)
			}
			require.Equal(t, []uint64{1}, call(a, "fac", 0))
		})
	}
}

func TestGoEngineCompilationCache(t *testing.T) {
	ctx := t.Context()
	cache := wazero.NewCompilationCache()
	defer cache.Close(ctx)

	// Populate one public cache with all three engines. The float module
	// distinguishes GoEngine from an accidentally reused stock engine.
	floats := binaryencoding.EncodeModule(&wasm.Module{TypeSection: []wasm.FunctionType{
		{Params: []wasm.ValueType{wasm.ValueTypeF32}},
	}})
	for _, engine := range goEngineConfigs() {
		r := wazero.NewRuntimeWithConfig(ctx, engine.cfg.WithCompilationCache(cache))
		_, err := r.CompileModule(ctx, floats)
		if engine.name == "goengine" {
			require.Error(t, err)
			require.Contains(t, strings.ToLower(err.Error()), "goengine")
		} else {
			require.NoError(t, err)
		}
		fac, err := r.Instantiate(ctx, goEngineFactorial)
		require.NoError(t, err)
		got, err := fac.ExportedFunction("fac-ssa").Call(ctx, 5)
		require.NoError(t, err)
		require.Equal(t, []uint64{120}, got)
		require.NoError(t, r.Close(ctx))
	}

	// This existing fixture carries two values around a loop. Take separate
	// handles to the same code, release one, then use the other concurrently.
	cfg := wazero.NewRuntimeConfigGoCompiler().WithCompilationCache(cache)
	r := wazero.NewRuntimeWithConfig(ctx, cfg)
	defer r.Close(ctx)
	other := wazero.NewRuntimeWithConfig(ctx, cfg)
	defer other.Close(ctx)
	first, err := other.CompileModule(ctx, goEngineFactorial)
	require.NoError(t, err)
	second, err := r.CompileModule(ctx, goEngineFactorial)
	require.NoError(t, err)
	require.NoError(t, first.Close(ctx))
	m, err := r.InstantiateModule(ctx, second, wazero.NewModuleConfig())
	require.NoError(t, err)
	require.NoError(t, second.Close(ctx))

	var wg sync.WaitGroup
	for i := uint64(1); i <= 12; i++ {
		wg.Go(func() {
			stack := []uint64{i}
			if err := m.ExportedFunction("fac-ssa").CallWithStack(ctx, stack); err != nil {
				t.Error(err)
				return
			}
			want := uint64(1)
			for n := uint64(2); n <= i; n++ {
				want *= n
			}
			if stack[0] != want {
				t.Errorf("fac-ssa(%d) returned %d, want %d", i, stack[0], want)
			}
		})
	}
	wg.Wait()
}

func TestGoEngineCancelLiveLoop(t *testing.T) {
	for _, engine := range goEngineConfigs() {
		t.Run(engine.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := wazero.NewRuntimeWithConfig(t.Context(), engine.cfg.WithCloseOnContextDone(true))
			defer r.Close(t.Context())

			ready := make(chan struct{})
			_, err := r.NewHostModuleBuilder("host").NewFunctionBuilder().
				WithFunc(func() { close(ready) }).Export("ready").Instantiate(t.Context())
			require.NoError(t, err)
			m, err := r.Instantiate(t.Context(), goEngineSpin)
			require.NoError(t, err)
			done := make(chan error, 1)
			go func() {
				_, err := m.ExportedFunction("spin").Call(ctx)
				done <- err
			}()
			select {
			case <-ready:
				cancel() // The host was called from inside the loop.
			case err := <-done:
				t.Fatalf("unexpected return before ready: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("guest did not signal ready")
			}
			select {
			case err := <-done:
				require.ErrorIs(t, err, context.Canceled)
				require.True(t, m.IsClosed())
			case <-time.After(5 * time.Second):
				t.Fatal("cancellation did not stop a live loop")
			}
		})
	}
}

func TestGoEngineRejectsUnsupported(t *testing.T) {
	ctx := t.Context()
	ref := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter())
	defer ref.Close(ctx)
	r := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigGoCompiler())
	defer r.Close(ctx)

	for name, body := range map[string][]byte{
		"dead float": {wasm.OpcodeUnreachable, wasm.OpcodeF32Const, 0, 0, 0, 0, wasm.OpcodeDrop},
		"reference":  {wasm.OpcodeRefNull, wasm.ValueTypeExternref.Kind(), wasm.OpcodeDrop},
		"simd":       {wasm.OpcodeVecPrefix, wasm.OpcodeVecV128Const, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, wasm.OpcodeDrop},
		"bulk memory": {
			wasm.OpcodeI32Const, 0, wasm.OpcodeI32Const, 0, wasm.OpcodeI32Const, 0,
			wasm.OpcodeMiscPrefix, wasm.OpcodeMiscMemoryCopy, 0, 0,
		},
		"table":    nil,
		"listener": nil,
	} {
		t.Run(name, func(t *testing.T) {
			m := &wasm.Module{
				TypeSection:     []wasm.FunctionType{{}},
				FunctionSection: []wasm.Index{0},
				MemorySection:   &wasm.Memory{Min: 1},
				CodeSection:     []wasm.Code{{Body: append(body, wasm.OpcodeEnd)}},
			}
			callCtx := ctx
			switch name {
			case "table":
				m.TableSection = []wasm.Table{{Type: wasm.RefTypeFuncref}}
			case "listener":
				callCtx = experimental.WithFunctionListenerFactory(ctx, experimental.FunctionListenerFactoryFunc(func(api.FunctionDefinition) experimental.FunctionListener {
					return experimental.FunctionListenerFunc(func(context.Context, api.Module, api.FunctionDefinition, []uint64, experimental.StackIterator) {})
				}))
			}
			src := binaryencoding.EncodeModule(m)
			_, err := ref.CompileModule(callCtx, src)
			require.NoError(t, err) // Must reach the engine after normal validation.
			_, err = r.CompileModule(callCtx, src)
			require.Error(t, err)
			require.Contains(t, strings.ToLower(err.Error()), "goengine")
		})
	}
}
