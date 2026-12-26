//go:build wazero_goengine && wazero_goengine_probe && linux && amd64 && cgo

package goengine

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/internal/wasm"
	"github.com/tetratelabs/wazero/internal/wasm/binary"
)

// ProbeResult is exposed only to the external probe test. Nil imports mean
// decoding stopped before we could inspect them, distinct from zero imports.
type ProbeResult struct {
	Configuration    string              `json:"configuration"`
	Phase            string              `json:"phase"`
	Diagnostic       string              `json:"diagnostic"`
	DeclaredFeatures string              `json:"declared_features"`
	Imports          []map[string]string `json:"imports"`
	Tables           int                 `json:"tables"`
	Elements         int                 `json:"elements"`
	Functions        int                 `json:"funcs"`
}

// Use the same proposal combinations as the stateful GoEngine spectests.
const probeRefs = experimental.CoreFeaturesTypedFunctionReferences | experimental.CoreFeaturesTailCall

var probeFeatures = map[string]api.CoreFeatures{
	"v1":                        api.CoreFeaturesV1,
	"v2":                        api.CoreFeaturesV2,
	"exception-handling":        api.CoreFeaturesV2 | experimental.CoreFeaturesExceptionHandling | probeRefs,
	"extended-const":            api.CoreFeaturesV2 | experimental.CoreFeaturesExtendedConst,
	"tail-call":                 api.CoreFeaturesV2 | experimental.CoreFeaturesTailCall,
	"threads":                   api.CoreFeaturesV2 | experimental.CoreFeaturesThreads,
	"typed-function-references": api.CoreFeaturesV2 | probeRefs,
}

// ProbeModule stops before native compilation. In particular a successful
// lower of an assert_unlinkable module says nothing about the assertion.
func ProbeModule(raw []byte, suite string) (ProbeResult, error) {
	f, ok := probeFeatures[suite]
	if !ok {
		return ProbeResult{}, fmt.Errorf("unknown probe feature set %q", suite)
	}
	// Mirror engineLessConfig and runtime.CompileModule, including DWARF and
	// the default WithCloseOnContextDone(false).
	p := ProbeResult{Configuration: fmt.Sprintf("%s (%#x), dwarf=true, termination=false", suite, uint64(f)), Phase: "decode"}
	m, err := binary.DecodeModule(raw, f, wasm.MemoryLimitPages, false, true, false)
	if err == nil {
		if err = p.declarations(m); err != nil {
			return p, err
		}
		p.Phase = "validate"
		err = m.Validate(f)
	}
	if err == nil {
		p.Phase = "lower"
		_, err = lowerModule(m, false)
	}
	if err == nil {
		p.Phase = "lower_ok"
	} else {
		p.Diagnostic = err.Error()
	}
	return p, nil
}

// Keep other visible dependencies even when the first rejection masks them.
// This is a declaration inventory, not a scan for all unsupported opcodes.
func (p *ProbeResult) declarations(m *wasm.Module) error {
	_, globals, memory, tables, tags, err := m.AllDeclarations()
	if err != nil {
		return err
	}
	p.Tables, p.Elements, p.Functions = len(tables), len(m.ElementSection), len(m.CodeSection)
	p.Imports = make([]map[string]string, len(m.ImportSection))
	for i, imp := range m.ImportSection {
		kind := wasm.ExternTypeName(imp.Type)
		if imp.Type == wasm.ExternTypeFunc {
			kind = "function" // WebAssembly.Module.imports spelling.
		}
		p.Imports[i] = map[string]string{"module": imp.Module, "name": imp.Name, "kind": kind}
	}
	features := map[string]bool{}
	if p.Tables+p.Elements > 0 {
		features["table"] = true
	}
	if len(tags) > 0 {
		features["tag"] = true
	}
	if memory != nil && memory.IsShared {
		features["shared"] = true
	}
	for i := range m.DataSection {
		if m.DataSection[i].IsPassive() {
			features["passive"] = true
		}
	}
	add := func(types ...wasm.ValueType) {
		for _, typ := range types {
			if typ != wasm.ValueTypeI32 && typ != wasm.ValueTypeI64 {
				features[wasm.ValueTypeName(typ)] = true
			}
		}
	}
	for _, g := range globals {
		add(g.ValType)
	}
	for i := range m.TypeSection {
		t := &m.TypeSection[i]
		add(t.Params...)
		add(t.Results...)
		if t.RecGroupSize > 1 {
			features["rec"] = true
		}
	}
	for i := range m.CodeSection {
		add(m.CodeSection[i].LocalTypes...)
	}
	p.DeclaredFeatures = strings.Join(slices.Sorted(maps.Keys(features)), "|")
	return nil
}
