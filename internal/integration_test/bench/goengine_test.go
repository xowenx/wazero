//go:build wazero_goengine && linux && amd64 && cgo

package bench

import (
	"testing"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/internal/testing/require"
)

// The stock benchmarks still run in full. Only defer their GoEngine variants
// while these exact, unmodified modules are rejected for the recorded reason.
func TestGoEngineBenchmarkInputs(t *testing.T) {
	ctx := t.Context()
	r := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigGoCompiler())
	defer r.Close(ctx)
	for _, tc := range []struct {
		name    string
		input   []byte
		blocker string
	}{
		{"BenchmarkCompilation", caseWasm, "unsupported table or element segment"},
		{"BenchmarkInitialization", caseWasm, "unsupported table or element segment"},
		{"BenchmarkInvocation", caseWasm, "unsupported table or element segment"},
		{"BenchmarkHostFunctionCall", hostCallModuleBinary(), "unsupported value type f32"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := r.CompileModule(ctx, tc.input)
			require.Error(t, err, "review GoEngine eligibility for "+tc.name)
			require.Contains(t, err.Error(), "goengine:")
			require.Contains(t, err.Error(), tc.blocker)
			t.Skipf("GoEngine v0.1: %v", err)
		})
	}
}
