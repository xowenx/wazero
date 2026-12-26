//go:build wazero_goengine && linux && amd64 && cgo

package wazero_test

import (
	"errors"
	"math"
	"testing"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/internal/testing/binaryencoding"
	"github.com/tetratelabs/wazero/internal/testing/require"
	"github.com/tetratelabs/wazero/internal/wasm"
	"github.com/tetratelabs/wazero/internal/wasmruntime"
)

// Generate one exported function per integer operation. Grouping them into a
// single module keeps the number of native plugin loads bounded.
func integerOpsModule() *wasm.Module {
	m := &wasm.Module{}
	add := func(first, last byte, result wasm.ValueType, params ...wasm.ValueType) {
		sig := uint32(len(m.TypeSection))
		m.TypeSection = append(m.TypeSection, wasm.FunctionType{Params: params, Results: []wasm.ValueType{result}})
		for op := first; op <= last; op++ {
			body := []byte{wasm.OpcodeLocalGet, 0}
			if len(params) == 2 {
				body = append(body, wasm.OpcodeLocalGet, 1)
			}
			m.ExportSection = append(m.ExportSection, wasm.Export{
				Type: wasm.ExternTypeFunc, Name: wasm.InstructionName(op), Index: uint32(len(m.CodeSection)),
			})
			m.FunctionSection = append(m.FunctionSection, sig)
			m.CodeSection = append(m.CodeSection, wasm.Code{Body: append(body, op, wasm.OpcodeEnd)})
		}
	}
	const i32, i64 = wasm.ValueTypeI32, wasm.ValueTypeI64
	add(wasm.OpcodeI32Eqz, wasm.OpcodeI32Eqz, i32, i32)
	add(wasm.OpcodeI64Eqz, wasm.OpcodeI64Eqz, i32, i64)
	add(wasm.OpcodeI32Eq, wasm.OpcodeI32GeU, i32, i32, i32)
	add(wasm.OpcodeI64Eq, wasm.OpcodeI64GeU, i32, i64, i64)
	add(wasm.OpcodeI32Clz, wasm.OpcodeI32Popcnt, i32, i32)
	add(wasm.OpcodeI64Clz, wasm.OpcodeI64Popcnt, i64, i64)
	add(wasm.OpcodeI32Add, wasm.OpcodeI32Rotr, i32, i32, i32)
	add(wasm.OpcodeI64Add, wasm.OpcodeI64Rotr, i64, i64, i64)
	add(wasm.OpcodeI32WrapI64, wasm.OpcodeI32WrapI64, i32, i64)
	add(wasm.OpcodeI64ExtendI32S, wasm.OpcodeI64ExtendI32U, i64, i32)
	add(wasm.OpcodeI32Extend8S, wasm.OpcodeI32Extend16S, i32, i32)
	add(wasm.OpcodeI64Extend8S, wasm.OpcodeI64Extend32S, i64, i64)
	return m
}

func TestGoEngineIntegerOps(t *testing.T) {
	ctx := t.Context()
	m := integerOpsModule()
	src := binaryencoding.EncodeModule(m)
	engines := goEngineConfigs()
	modules := make([]api.Module, len(engines))
	for i, engine := range engines {
		r := wazero.NewRuntimeWithConfig(ctx, engine.cfg)
		defer r.Close(ctx)
		var err error
		modules[i], err = r.Instantiate(ctx, src)
		require.NoError(t, err, engine.name)
	}

	for _, exp := range m.ExportSection {
		t.Run(exp.Name, func(t *testing.T) {
			funcs := make([]api.Function, len(modules))
			for i, instance := range modules {
				funcs[i] = instance.ExportedFunction(exp.Name)
			}
			sig := funcs[0].Definition()
			params := sig.ParamTypes()
			result := sig.ResultTypes()[0]
			// Shift and rotate counts include the width and exceed it.
			values := []uint64{0, 1, 2, 31, 32, 33, 63, 64, 65, 0x80, 0x8001, 0x7fffffff, 1 << 31, math.MaxUint32}
			if params[0] == api.ValueTypeI64 {
				values = append(values, 0x1010202030304040, math.MaxInt64, 1<<63, math.MaxUint64)
			}
			ys := values
			if len(params) == 1 {
				ys = values[:1]
			}
			call := func(f api.Function, x, y uint64) (uint64, *wasmruntime.Error) {
				stack := [2]uint64{x, y}
				if err := f.CallWithStack(ctx, stack[:len(params)]); err != nil {
					var trap *wasmruntime.Error
					if !errors.As(err, &trap) {
						t.Fatal(err)
					}
					return 0, trap
				}
				// wazevo may overwrite only the low word of an i64
				// parameter when returning an i32 in its slot.
				if result == api.ValueTypeI32 {
					return uint64(api.DecodeU32(stack[0])), nil
				}
				return stack[0], nil
			}

			for _, x := range values {
				for _, y := range ys {
					want, wantTrap := call(funcs[0], x, y) // interpreter
					for i := 1; i < len(funcs); i++ {
						got, trap := call(funcs[i], x, y)
						if got != want || trap != wantTrap {
							t.Fatalf("%s(%#x,%#x) returned %#x, %v. Interpreter returned %#x, %v",
								engines[i].name, x, y, got, trap, want, wantTrap)
						}
					}
				}
			}
		})
	}
}
