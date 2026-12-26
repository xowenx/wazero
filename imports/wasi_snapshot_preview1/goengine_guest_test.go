//go:build wazero_goengine && linux && amd64 && cgo

package wasi_snapshot_preview1_test

import (
	"testing"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/internal/testing/binaryencoding"
	"github.com/tetratelabs/wazero/internal/testing/require"
	"github.com/tetratelabs/wazero/internal/wasip1"
	"github.com/tetratelabs/wazero/internal/wasm"
)

// Both exports invoke the same host function with the same arguments.
// payload returns the number of bytes needed for argv without NULs. This
// exercises Wasm control flow, two loads and subtraction after the host call.
func argsGuest() []byte {
	call := []byte{wasm.OpcodeLocalGet, 0, wasm.OpcodeLocalGet, 1, wasm.OpcodeCall, 0}
	payload := append(call[:len(call):len(call)],
		wasm.OpcodeIf, 0x40, wasm.OpcodeUnreachable, wasm.OpcodeEnd, // trap on errno
		wasm.OpcodeLocalGet, 1, wasm.OpcodeI32Load, 2, 0,
		wasm.OpcodeLocalGet, 0, wasm.OpcodeI32Load, 2, 0,
		wasm.OpcodeI32Sub, wasm.OpcodeEnd)
	return binaryencoding.EncodeModule(&wasm.Module{
		TypeSection:     []wasm.FunctionType{{Params: []wasm.ValueType{wasm.ValueTypeI32, wasm.ValueTypeI32}, Results: []wasm.ValueType{wasm.ValueTypeI32}}},
		ImportSection:   []wasm.Import{{Module: wasi_snapshot_preview1.ModuleName, Name: wasip1.ArgsSizesGetName, Type: wasm.ExternTypeFunc}},
		MemorySection:   &wasm.Memory{Min: 1},
		FunctionSection: []wasm.Index{0, 0},
		CodeSection:     []wasm.Code{{Body: append(call, wasm.OpcodeEnd)}, {Body: payload}},
		ExportSection:   []wasm.Export{{Name: "proxy", Type: wasm.ExternTypeFunc, Index: 1}, {Name: "payload", Type: wasm.ExternTypeFunc, Index: 2}},
	})
}

var guestEngines = []struct {
	name   string
	config wazero.RuntimeConfig
}{
	{"goengine", wazero.NewRuntimeConfigGoCompiler()},
	{"wazevo", wazero.NewRuntimeConfigCompiler()},
	{"interpreter", wazero.NewRuntimeConfigInterpreter()},
}

func newArgsGuest(t testing.TB, cfg wazero.RuntimeConfig, bin []byte, args wazero.ModuleConfig) api.Module {
	c := t.Context()
	r := wazero.NewRuntimeWithConfig(c, cfg)
	t.Cleanup(func() { require.NoError(t, r.Close(testCtx)) })
	_, err := wasi_snapshot_preview1.Instantiate(c, r)
	require.NoError(t, err)
	m, err := r.InstantiateWithConfig(c, bin, args)
	require.NoError(t, err)
	return m
}

func TestGoEngineWASIGuest(t *testing.T) {
	bin := argsGuest()
	for _, ec := range guestEngines {
		t.Run(ec.name, func(t *testing.T) {
			m := newArgsGuest(t, ec.config, bin, wazero.NewModuleConfig().WithArgs("ab", "xyz"))
			for _, tc := range []struct {
				name string
				want uint64
			}{{"proxy", 0}, {"payload", 5}} {
				require.True(t, m.Memory().WriteUint64Le(16, ^uint64(0)))
				got, err := m.ExportedFunction(tc.name).Call(t.Context(), 16, 20)
				require.NoError(t, err)
				require.Equal(t, []uint64{tc.want}, got)
				n, ok := m.Memory().ReadUint32Le(16)
				require.True(t, ok)
				require.Equal(t, uint32(2), n)
				size, ok := m.Memory().ReadUint32Le(20)
				require.True(t, ok)
				require.Equal(t, uint32(7), size)
			}
			_, err := m.ExportedFunction("payload").Call(t.Context(), 65536, 4)
			require.Error(t, err)
			require.Contains(t, err.Error(), "unreachable")
		})
	}
}

func BenchmarkWASIGuest(b *testing.B) {
	bin := argsGuest()
	for _, ec := range guestEngines {
		b.Run(ec.name, func(b *testing.B) {
			m := newArgsGuest(b, ec.config, bin, configArgsEnviron)
			for _, tc := range []struct {
				name string
				want uint64
			}{{"proxy", 0}, {"payload", uint64(len("aa=bbbb") + len("cccccc=dddddddd") + len("eeeeeeeeee=ffffffffffff"))}} {
				b.Run(tc.name, func(b *testing.B) {
					f := m.ExportedFunction(tc.name)
					ctx := b.Context()
					got, err := f.Call(ctx, 0, 4)
					require.NoError(b, err)
					require.Equal(b, []uint64{tc.want}, got)
					b.ReportAllocs()
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						got, err = f.Call(ctx, 0, 4)
						if err != nil {
							b.Fatal(err)
						}
					}
					b.StopTimer()
					require.Equal(b, []uint64{tc.want}, got)
				})
			}
		})
	}
}
