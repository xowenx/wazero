//go:build wazero_goengine && linux && amd64 && cgo

package spectest

import (
	"math"
	"testing"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/internal/integration_test/spectest/v2"
	"github.com/tetratelabs/wazero/internal/testing/binaryencoding"
	"github.com/tetratelabs/wazero/internal/wasm"
)

// TestGoEngineCoreV2 runs whole, explicitly selected scripts. Keep this list
// fixed so a regression in lowering cannot silently remove a test. Only names
// and start need imports. The standard support module also defines tables and
// floats, so provide its two required no-op exports with identical signatures.
func TestGoEngineCoreV2(t *testing.T) {
	support := binaryencoding.EncodeModule(&wasm.Module{
		NameSection:     &wasm.NameSection{ModuleName: "spectest"},
		TypeSection:     []wasm.FunctionType{{}, {Params: []wasm.ValueType{wasm.ValueTypeI32}}},
		FunctionSection: []wasm.Index{0, 1},
		ExportSection: []wasm.Export{
			{Name: "print", Type: wasm.ExternTypeFunc, Index: 0},
			{Name: "print_i32", Type: wasm.ExternTypeFunc, Index: 1},
		},
		CodeSection: []wasm.Code{{Body: []byte{wasm.OpcodeEnd}}, {Body: []byte{wasm.OpcodeEnd}}},
	})
	config := wazero.NewRuntimeConfigGoCompiler()
	for _, name := range []string{
		"comments", "fac", "forward", "i32", "i64", "int_exprs", "int_literals",
		"labels", "memory_size", "names", "skip-stack-guard-page", "start", "store", "switch",
	} {
		runCase(t, v2.Testcases, name, t.Context(), config, -1, 0, math.MaxInt, support)
	}
}
