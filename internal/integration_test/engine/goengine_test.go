//go:build wazero_goengine && linux && amd64 && cgo

package adhoc

import (
	"testing"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
)

// Exercise the upstream runtime-parameterized cases, including newly added
// cases, with the same configuration flags. Keep skips local to GoEngine.
func TestGoEngineUpstream(t *testing.T) {
	const (
		numeric  = "floating-point or SIMD guest signature"
		table    = "tables and indirect calls"
		listener = "function listeners"
		shared   = "shared memory and atomics"
	)
	blocked := map[string]string{
		"huge stack": numeric,
		"import functions with reference type in signature":                           "reference types",
		"user-defined primitive in host func":                                         numeric,
		"lookup function":                                                             table,
		"module memory":                                                               "passive data segments",
		"two indirection to host":                                                     listener,
		"before listener globals":                                                     listener,
		"before listener stack iterator":                                              listener,
		"before listener stack iterator offsets":                                      listener,
		"many params many results / doubler":                                          numeric,
		"many params many results / doubler / listener":                               listener,
		"many params many results / call_many_consts":                                 numeric,
		"many params many results / call_many_consts / listener":                      listener,
		"many params many results / swapper":                                          numeric,
		"many params many results / swapper / listener":                               listener,
		"many params many results / main":                                             numeric,
		"many params many results / main / listener":                                  listener,
		"many params many results / call_many_consts_and_pick_last_vector":            numeric,
		"many params many results / call_many_consts_and_pick_last_vector / listener": listener,
		"close table importing module":                                                table,
		"close table exporting module":                                                table,
		"huge binary":                                                                 "40,000 functions exceed the v0.1 native compiler resource budget",
		"4 GiB memory":                                                                "memory.fill and memory.copy",
		"concurrent compilation, instantiation and execution":                         "v0.1 cannot unload hundreds of native plugins",
		"tinygo":                     table,
		"zig":                        "DWARF source locations in stack traces",
		"cc":                         table,
		"rust":                       table,
		"increment guarded by mutex": shared,
		"atomic add":                 shared,
		"atomic sub":                 shared,
		"atomic xor":                 shared,
	}

	cfg := wazero.NewRuntimeConfigGoCompiler()
	for _, group := range []struct {
		name   string
		cases  map[string]testCase
		config wazero.RuntimeConfig
	}{
		{"adhoc", tests, cfg.WithCloseOnContextDone(true)},
		{"hammer", hammers, cfg},
		{"dwarf", dwarfTests, cfg},
		{"threads", threadTests, cfg.WithCoreFeatures(api.CoreFeaturesV2 | experimental.CoreFeaturesThreads)},
	} {
		t.Run(group.name, func(t *testing.T) {
			for name, tc := range group.cases {
				t.Run(name, func(t *testing.T) {
					// Some table keys contain slashes. Report their boundary explicitly
					// so CI can distinguish cases from nested assertions.
					t.Logf("GOENGINE_CASE %s", name)
					if reason, skip := blocked[name]; skip {
						t.Skip("GoEngine v0.1: " + reason)
					}
					r := wazero.NewRuntimeWithConfig(testCtx, group.config)
					defer r.Close(testCtx)
					if name == "host function with numeric parameter" {
						testHostFunctionNumericTypes(t, r, false)
						return
					}
					tc.f(t, r)
				})
			}
		})
	}
	for name := range blocked {
		if tests[name].f == nil && hammers[name].f == nil && dwarfTests[name].f == nil && threadTests[name].f == nil {
			t.Errorf("stale GoEngine skip: %s", name)
		}
	}
}
