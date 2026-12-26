//go:build wazero_goengine && linux && amd64 && cgo

package fuzzcases

import (
	"bytes"
	"testing"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/experimental/logging"
	"github.com/tetratelabs/wazero/internal/testing/nodiff"
	"github.com/tetratelabs/wazero/internal/testing/require"
)

// Use the exact assertions run by the stock engines. Run sequentially since
// 733 exercises a store above the 2 GiB boundary.
func TestGoEngineFuzzCases(t *testing.T) {
	for _, tc := range []struct {
		id     string
		replay func(*testing.T, wazero.Runtime)
	}{
		{"708", replay708}, {"725", replay725}, {"733", replay733},
		{"1812", replay1812}, {"2017", replay2017}, {"2070", replay2070},
	} {
		t.Run(tc.id, func(t *testing.T) {
			r := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigGoCompiler())
			defer r.Close(ctx)
			tc.replay(t, r)
		})
	}
}

// Test2078 needs the log comparison in nodiff. Keep that test intact until
// the same differential oracle can be run against GoEngine.
func TestGoEngine2078ListenerBlocker(t *testing.T) {
	var logs bytes.Buffer
	c := experimental.WithFunctionListenerFactory(ctx, logging.NewLoggingListenerFactory(&logs))
	r := wazero.NewRuntimeWithConfig(c, wazero.NewRuntimeConfigGoCompiler().WithCoreFeatures(nodiff.CoreFeatures))
	defer r.Close(c)
	_, err := r.CompileModule(c, getWasmBinary(t, "2078"))
	require.EqualError(t, err, "goengine: function listeners are unsupported")
}
