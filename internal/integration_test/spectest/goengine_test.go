//go:build wazero_goengine && linux && amd64 && cgo

package spectest

import (
	"embed"
	"encoding/json"
	"io/fs"
	"math"
	"path"
	"strings"
	"testing"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/internal/testing/binaryencoding"
	"github.com/tetratelabs/wazero/internal/testing/require"
	"github.com/tetratelabs/wazero/internal/wasm"
)

//go:embed */testdata/*.json */testdata/*.wasm
var goEngineSpecs embed.FS

// Each entry names a specific module that blocks a whole stateful script.
// A new script runs by default. A stale or changed blocker fails the test.
//
//go:embed testdata/goengine-skips.json
var goEngineSkips []byte

func TestGoEngineCoreV1(t *testing.T) { runGoEngineSuite(t, "v1", api.CoreFeaturesV1) }
func TestGoEngineCoreV2(t *testing.T) { runGoEngineSuite(t, "v2", api.CoreFeaturesV2) }

func TestGoEngineProposals(t *testing.T) {
	const refs = experimental.CoreFeaturesTypedFunctionReferences | experimental.CoreFeaturesTailCall
	features := map[string]api.CoreFeatures{
		"exception-handling":        experimental.CoreFeaturesExceptionHandling | refs,
		"extended-const":            experimental.CoreFeaturesExtendedConst,
		"tail-call":                 experimental.CoreFeaturesTailCall,
		"threads":                   experimental.CoreFeaturesThreads,
		"typed-function-references": refs,
	}
	suites, err := fs.Glob(goEngineSpecs, "*/testdata")
	require.NoError(t, err)
	for _, dir := range suites {
		name := path.Dir(dir)
		if name == "v1" || name == "v2" {
			continue
		}
		flags, ok := features[name]
		require.True(t, ok, "missing GoEngine feature flags for "+name)
		t.Run(name, func(t *testing.T) { runGoEngineSuite(t, name, api.CoreFeaturesV2|flags) })
		delete(features, name)
	}
	require.Equal(t, 0, len(features))
}

func runGoEngineSuite(t *testing.T, suite string, features api.CoreFeatures) {
	// The upstream support module also defines tables and floats. Keep the
	// original integer imports, initial values and memory limits needed here.
	support := binaryencoding.EncodeModule(&wasm.Module{
		NameSection:     &wasm.NameSection{ModuleName: "spectest"},
		TypeSection:     []wasm.FunctionType{{}, {Params: []wasm.ValueType{wasm.ValueTypeI32}}},
		FunctionSection: []wasm.Index{0, 1},
		MemorySection:   &wasm.Memory{Min: 1, Cap: 1, Max: 2, IsMaxEncoded: true},
		GlobalSection: []wasm.Global{{
			Type: wasm.GlobalType{ValType: wasm.ValueTypeI32},
			Init: wasm.NewConstantExpressionFromI32(666),
		}},
		ExportSection: []wasm.Export{
			{Name: "print", Type: wasm.ExternTypeFunc, Index: 0},
			{Name: "print_i32", Type: wasm.ExternTypeFunc, Index: 1},
			{Name: "memory", Type: wasm.ExternTypeMemory, Index: 0},
			{Name: "global_i32", Type: wasm.ExternTypeGlobal, Index: 0},
		},
		CodeSection: []wasm.Code{{Body: []byte{wasm.OpcodeEnd}}, {Body: []byte{wasm.OpcodeEnd}}},
	})
	files, err := fs.Sub(goEngineSpecs, suite)
	require.NoError(t, err)
	scripts, err := fs.Glob(files, "testdata/*.json")
	require.NoError(t, err)
	require.True(t, len(scripts) != 0)

	var reasons map[string][]string
	require.NoError(t, json.Unmarshal(goEngineSkips, &reasons))
	type blocker struct{ file, reason string }
	skips := map[string]blocker{}
	for reason, modules := range reasons {
		for _, module := range modules {
			if path.Dir(module) != suite {
				continue
			}
			file := path.Base(module)
			name := strings.TrimSuffix(file, ".wasm")
			name = strings.TrimSuffix(name, path.Ext(name))
			_, duplicate := skips[name]
			require.False(t, duplicate, module)
			skips[name] = blocker{file, reason}
		}
	}

	ctx := t.Context()
	config := wazero.NewRuntimeConfigGoCompiler().WithCoreFeatures(features)
	r := wazero.NewRuntimeWithConfig(ctx, config)
	defer r.Close(ctx)
	for _, script := range scripts {
		name := strings.TrimSuffix(path.Base(script), ".json")
		if skip, ok := skips[name]; ok {
			delete(skips, name)
			t.Run(name, func(t *testing.T) {
				raw, err := fs.ReadFile(files, testdataPath(skip.file))
				require.NoError(t, err)
				_, err = r.CompileModule(ctx, raw)
				require.Error(t, err, "remove the stale skip for "+skip.file)
				require.Contains(t, err.Error(), "goengine:")
				require.Contains(t, err.Error(), skip.reason)
				t.Skipf("%s: %s", skip.file, skip.reason)
			})
			continue
		}
		raw, err := fs.ReadFile(files, script)
		require.NoError(t, err)
		var base testbase
		require.NoError(t, json.Unmarshal(raw, &base))
		binary := false
		for _, c := range base.Commands {
			binary = binary || strings.HasSuffix(c.Filename, ".wasm")
		}
		if !binary {
			t.Run(name, func(t *testing.T) { t.Skip("text-only script, wazero has no WAT loader") })
			continue
		}
		runCase(t, files, name, ctx, config, -1, 0, math.MaxInt, support)
	}
	if len(skips) > 0 {
		t.Fatalf("skips for missing scripts: %v", skips)
	}
}
