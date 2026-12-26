//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"testing"

	"github.com/tetratelabs/wazero/api"
	v1 "github.com/tetratelabs/wazero/internal/integration_test/spectest/v1"
	v2 "github.com/tetratelabs/wazero/internal/integration_test/spectest/v2"
	"github.com/tetratelabs/wazero/internal/testing/require"
	"github.com/tetratelabs/wazero/internal/wasm"
	"github.com/tetratelabs/wazero/internal/wasm/binary"
)

// TestLowerCorpus checks frame and label invariants for all accepted spec
// modules. Batch the distinct bodies into one plugin to exercise code generation
// without linking hundreds of libraries. This does not execute the spec scripts.
func TestLowerCorpus(t *testing.T) {
	seen := map[string]bool{}
	var batch []functionPlan
	for _, suite := range []struct {
		name                                    string
		files                                   fs.FS
		features                                api.CoreFeatures
		modules, validated, accepted, functions int
	}{
		{"v1", v1.Testcases, api.CoreFeaturesV1, 2527, 868, 297, 867},
		{"v2", v2.Testcases, api.CoreFeaturesV2, 4581, 1721, 348, 926},
	} {
		files, err := fs.Glob(suite.files, "testdata/*.wasm")
		require.NoError(t, err)
		var validated, accepted, functions int
		for _, path := range files {
			raw, err := fs.ReadFile(suite.files, path)
			require.NoError(t, err)
			m, err := binary.DecodeModule(raw, suite.features, wasm.MemoryLimitPages, false, false, false)
			if err != nil || m.Validate(suite.features) != nil {
				continue // Includes malformed and invalid module tests.
			}
			validated++
			plans, err := lowerModule(m, true)
			if err != nil {
				continue // Outside the integer subset.
			}
			accepted++
			functions += len(plans)
			require.Equal(t, len(m.CodeSection), len(plans))
			funcs, _, _, _, _, err := m.AllDeclarations()
			require.NoError(t, err)
			for i, p := range plans {
				name := fmt.Sprintf("%s/%s function[%d]", suite.name, path, m.ImportFunctionCount+uint32(i))
				sig := &m.TypeSection[m.FunctionSection[i]]
				results := len(sig.Results)
				require.Equal(t, uint32(len(sig.Params)), p.Params, name)
				require.Equal(t, uint32(results), p.Results, name)
				require.True(t, int(p.ResultBase)+results <= int(p.Slots), "%s result slots", name)
				checkCorpusPlan(t, name, p, funcs, m.TypeSection)
				data, err := json.Marshal(p)
				require.NoError(t, err)
				if !seen[string(data)] {
					seen[string(data)] = true
					batch = append(batch, p)
				}
			}
		}
		t.Logf("%s modules %d, validated %d, accepted %d, functions %d", suite.name, len(files), validated, accepted, functions)
		// Review both additions and losses when changing the supported subset.
		require.Equal(t, suite.modules, len(files), suite.name)
		require.Equal(t, suite.validated, validated, suite.name)
		require.Equal(t, suite.accepted, accepted, suite.name)
		require.Equal(t, suite.functions, functions, suite.name)
	}
	t.Logf("%d distinct function plans", len(batch))
	require.Equal(t, 811, len(batch))
	require.NoError(t, checkPlanBudget(batch))
	if !testing.Short() {
		entries, err := compileNative(t.Context(), batch)
		require.NoError(t, err)
		require.Equal(t, len(batch), len(entries))
	}
}

func checkCorpusPlan(t *testing.T, name string, p functionPlan, funcs []wasm.Index, types []wasm.FunctionType) {
	t.Helper()
	labels := map[uint32]bool{}
	for _, i := range p.Code {
		if i.Op == opLabel {
			require.True(t, i.D != 0 && !labels[i.D], "%s invalid label %d", name, i.D)
			labels[i.D] = true
		}
	}
	for pc, i := range p.Code {
		needed := uint64(max(i.D, i.X, i.Y)) + 1
		switch i.Op {
		case opLabel, opPoll, wasm.OpcodeUnreachable:
			continue
		case opJump, opJumpZero, opJumpNonzero, opJumpEqual:
			require.True(t, labels[i.D], "%s missing label %d", name, i.D)
			if i.Op == opJump {
				continue
			}
			needed = uint64(i.X) + 1
		case wasm.OpcodeCall:
			sig := &types[funcs[i.Imm]]
			require.Equal(t, uint32(len(sig.Params)), i.X, name)
			require.Equal(t, uint32(len(sig.Results)), i.Y, name)
			needed = uint64(i.D) + uint64(max(i.X, i.Y))
		case wasm.OpcodeI32Store, wasm.OpcodeI64Store, wasm.OpcodeI32Store8, wasm.OpcodeI32Store16,
			wasm.OpcodeI64Store8, wasm.OpcodeI64Store16, wasm.OpcodeI64Store32:
			needed = uint64(i.D) + 2
		case wasm.OpcodeI32Load, wasm.OpcodeI64Load, wasm.OpcodeI32Load8S, wasm.OpcodeI32Load8U, wasm.OpcodeI32Load16S,
			wasm.OpcodeI32Load16U, wasm.OpcodeI64Load8S, wasm.OpcodeI64Load8U, wasm.OpcodeI64Load16S, wasm.OpcodeI64Load16U,
			wasm.OpcodeI64Load32S, wasm.OpcodeI64Load32U, wasm.OpcodeMemoryGrow, wasm.OpcodeMemorySize,
			wasm.OpcodeGlobalGet, wasm.OpcodeGlobalSet:
			needed = uint64(i.D) + 1
		case wasm.OpcodeSelect:
			needed = max(needed, i.Imm+1)
		}
		require.True(t, needed <= uint64(p.Slots), "%s instruction %d %+v needs %d slots, got %d", name, pc, i, needed, p.Slots)
	}
}
