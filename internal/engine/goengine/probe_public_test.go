//go:build wazero_goengine && wazero_goengine_probe && linux && amd64 && cgo

package goengine_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/internal/engine/goengine"
	"github.com/tetratelabs/wazero/internal/testing/require"
)

// TestProbeModules is driven by .github/scripts/upstream/probe.py. Keep this
// outside the engine package so the public entry point can be cross-checked
// on the very same bytes, without introducing a package cycle.
func TestProbeModules(t *testing.T) {
	var inputs []struct {
		Suite, Target, Case, Kind, Path string
	}
	manifest, err := os.ReadFile(os.Getenv("GOENGINE_PROBE_INPUT"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(manifest, &inputs))
	require.True(t, len(inputs) > 0)
	out, err := os.Create(os.Getenv("GOENGINE_PROBE_OUTPUT"))
	require.NoError(t, err)
	defer func() { require.NoError(t, out.Close()) }()
	encoder := json.NewEncoder(out)
	ctx := t.Context()
	r := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigGoCompiler())
	defer func() { require.NoError(t, r.Close(ctx)) }()
	for _, in := range inputs {
		raw, err := os.ReadFile(in.Path)
		require.NoError(t, err)
		features := "v2"
		if in.Suite == "spec" {
			features = in.Target
		}
		p, err := goengine.ProbeModule(raw, features)
		require.NoError(t, err)
		check := "not_requested"
		switch in.Suite {
		case "core", "wasip1", "zig", "libsodium":
			// Never link a whole suite on a change of engine support.
			if p.Phase == "lower_ok" {
				t.Errorf("%s reached lowering, review the blocker", in.Path)
				check = "unexpected_lower_ok"
			} else if _, err = r.CompileModule(ctx, raw); err == nil || err.Error() != p.Diagnostic {
				t.Errorf("%s: expected %q from CompileModule, got %v", in.Path, p.Diagnostic, err)
				check = "mismatch"
			} else {
				check = "matched_rejection"
			}
		}
		require.NoError(t, encoder.Encode(struct {
			goengine.ProbeResult
			Suite  string `json:"suite"`
			Target string `json:"target"`
			Case   string `json:"case"`
			Kind   string `json:"kind"`
			SHA256 string `json:"sha256"`
			Bytes  int    `json:"bytes"`
			Check  string `json:"public_check"`
		}{p, in.Suite, in.Target, in.Case, in.Kind, fmt.Sprintf("%x", sha256.Sum256(raw)), len(raw), check}))
	}
}
