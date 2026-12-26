//go:build wazero_goengine && linux && amd64 && cgo

package wasi_snapshot_preview1_test

import (
	"testing"

	"github.com/tetratelabs/wazero"
)

// Run the same proxy modules and validation as the stock WASI benchmarks.
func BenchmarkGoEngineWASI(b *testing.B) {
	cfg := wazero.NewRuntimeConfigGoCompiler()
	b.Run("ArgsEnviron", func(b *testing.B) { benchmarkArgsEnviron(b, cfg) })
	b.Run("fdRead", func(b *testing.B) { benchmarkFdRead(b, cfg) })
	b.Run("fdReaddir", func(b *testing.B) { benchmarkFdReaddir(b, cfg) })
	b.Run("pathFilestat", func(b *testing.B) { benchmarkPathFilestat(b, cfg) })
	b.Run("fdWrite", func(b *testing.B) { benchmarkFdWrite(b, cfg) })
}
