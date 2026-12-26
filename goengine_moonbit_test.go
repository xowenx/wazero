//go:build wazero_goengine && linux && amd64 && cgo

package wazero_test

import (
	"crypto/sha256"
	_ "embed"
	"testing"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/internal/testing/require"
)

var (
	//go:embed examples/goengine/testdata/limit.wasm
	moonBitOriginal []byte
	//go:embed examples/goengine/testdata/limit.mvp.wasm
	moonBitMVP []byte
)

func TestGoEngineMoonBit(t *testing.T) {
	for _, engine := range goEngineConfigs() {
		t.Run(engine.name, func(t *testing.T) {
			ctx := t.Context()
			r := wazero.NewRuntimeWithConfig(ctx, engine.cfg)
			defer r.Close(ctx)

			start := time.Now()
			compiled, err := r.CompileModule(ctx, moonBitMVP)
			require.NoError(t, err)
			compileTime := time.Since(start)
			defer compiled.Close(ctx)
			m, err := r.InstantiateModule(ctx, compiled, wazero.NewModuleConfig().WithName("lowered"))
			require.NoError(t, err)
			result, err := m.ExportedFunction("used").Call(ctx, 2)
			require.NoError(t, err)
			first := time.Since(start)
			require.Equal(t, []uint64{0}, result)
			t.Logf("compile=%s compile_to_first_result=%s", compileTime, first)
			checkAccount(t, m)

			// This instance must not see the first one's reservations.
			fresh, err := r.InstantiateModule(ctx, compiled, wazero.NewModuleConfig().WithName("fresh"))
			require.NoError(t, err)
			checkAccount(t, fresh)
			t.Logf("input=limit.mvp.wasm sha256=%x phase=execute", sha256.Sum256(moonBitMVP))

			original, err := r.CompileModule(ctx, moonBitOriginal)
			if engine.name == "goengine" {
				require.Error(t, err)
				require.Contains(t, err.Error(), "goengine")
				require.Contains(t, err.Error(), "memory.fill")
				t.Logf("input=limit.wasm sha256=%x phase=lower diagnostic=%s", sha256.Sum256(moonBitOriginal), err)
				return
			}
			require.NoError(t, err)
			defer original.Close(ctx)
			m, err = r.InstantiateModule(ctx, original, wazero.NewModuleConfig())
			require.NoError(t, err)
			checkAccount(t, m)
			t.Logf("input=limit.wasm sha256=%x phase=execute", sha256.Sum256(moonBitOriginal))
		})
	}
}

func checkAccount(t *testing.T, m api.Module) {
	t.Helper()
	check := func(name string, want int32, args ...int32) {
		t.Helper()
		in := make([]uint64, len(args))
		for i, a := range args {
			in[i] = api.EncodeI32(a)
		}
		out, err := m.ExportedFunction(name).Call(t.Context(), in...)
		require.NoError(t, err)
		require.Equal(t, want, api.DecodeI32(out[0]), name)
	}
	check("used", 0, 2)
	check("reserve", 70, 2, 70, 100)
	check("reserve", -1, 2, 31, 100)
	check("used", 70, 2)
	check("reserve", 100, 2, 30, 100)
	check("reserve", -2, -1, 30, 100)
	check("reserve", -2, 32, 30, 100)
	check("reserve", -2, 2, 0, 100)
	check("used", 0, 3)
	check("used", 100, 2)
	check("work", int32(mixReference(4096, 123)), 4096, 123)
}

func mixReference(steps, seed uint32) uint32 {
	for range steps {
		seed = seed*1664525 + 1013904223
	}
	return seed
}

func BenchmarkGoEngineMoonBit(b *testing.B) {
	for _, engine := range goEngineConfigs() {
		b.Run(engine.name, func(b *testing.B) {
			ctx := b.Context()
			r := wazero.NewRuntimeWithConfig(ctx, engine.cfg)
			defer r.Close(ctx)
			m, err := r.Instantiate(ctx, moonBitMVP)
			if err != nil {
				b.Fatal(err)
			}
			for _, tc := range []struct {
				name  string
				steps uint32
			}{{"one", 1}, {"loop", 4096}} {
				b.Run(tc.name, func(b *testing.B) {
					f := m.ExportedFunction("work")
					want := mixReference(tc.steps, 123)
					stack := [2]uint64{uint64(tc.steps), 123}
					if err := f.CallWithStack(ctx, stack[:]); err != nil || uint32(stack[0]) != want {
						b.Fatalf("warmup = %d, %v, want %d", stack[0], err, want)
					}
					b.ReportAllocs()
					for b.Loop() {
						stack[0], stack[1] = uint64(tc.steps), 123
						if err := f.CallWithStack(ctx, stack[:]); err != nil {
							b.Fatal(err)
						}
					}
					if uint32(stack[0]) != want {
						b.Fatalf("got %d, want %d", stack[0], want)
					}
				})
			}
		})
	}
}
