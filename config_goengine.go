//go:build wazero_goengine && linux && amd64 && cgo

package wazero

import "github.com/tetratelabs/wazero/internal/engine/goengine"

// NewRuntimeConfigGoCompiler selects the experimental Go-native engine.
// It requires the wazero_goengine build tag, Linux/amd64, CGO, GCC and a
// matching Go 1.27.5 installation including compiler sources on PATH.
//
// Use only with small, trusted integer modules in a trusted build environment.
// Compilation starts external tools. Native plugins run with the host's
// privileges and remain loaded until process exit. The engine returns an
// error for unsupported features and uses only in-memory compilation caches.
func NewRuntimeConfigGoCompiler() RuntimeConfig {
	ret := engineLessConfig.clone()
	ret.engineKind = engineKindGoCompiler
	ret.newEngine = goengine.NewEngine
	return ret
}
