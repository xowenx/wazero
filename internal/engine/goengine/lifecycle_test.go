//go:build wazero_goengine && linux && amd64 && cgo

package goengine_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/internal/engine/goengine"
	"github.com/tetratelabs/wazero/internal/testing/require"
)

// TestGoEngineBuildLifecycle uses a new process so that no other test can
// preload a compiler or a plugin. Each input gets an independent runtime.
func TestGoEngineBuildLifecycle(t *testing.T) {
	if os.Getenv("GOENGINE_BUILD_CHILD") == "1" {
		measureCompilation(t)
		return
	}
	exe, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestGoEngineBuildLifecycle$")
	cmd.Env = append(cmd.Environ(), "GOENGINE_BUILD_CHILD=1")
	data, err := cmd.CombinedOutput()
	require.NoError(t, err, string(data))
	var n int
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "GOENGINE_BUILD ") {
			t.Log(line)
			n++
		}
	}
	require.Equal(t, 3, n)
}

type buildSample struct {
	Phase     string           `json:"phase"`
	SHA256    string           `json:"sha256"`
	CompileNS int64            `json:"compile_ns"`
	FirstNS   int64            `json:"compile_to_first_ns"`
	Stages    map[string]int64 `json:"stages_ns"`
	HostKiB   int64            `json:"host_peak_kib"`
	ChildKiB  int64            `json:"max_child_kib"`
}

func measureCompilation(t *testing.T) {
	for i, phase := range []string{"first", "different", "resident"} {
		path := "examples/goengine/testdata/limit.mvp.wasm"
		if i == 0 {
			path = "testdata/fac.wasm"
		}
		raw, err := os.ReadFile(filepath.Join("../../..", path))
		require.NoError(t, err)
		s := buildSample{Phase: phase, SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), Stages: map[string]int64{}}
		calls := map[string]int{}
		ctx := goengine.WithStageObserver(t.Context(), func(stage string, elapsed time.Duration) {
			calls[stage]++
			s.Stages[stage] += elapsed.Nanoseconds()
		})
		r := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigGoCompiler())
		start := time.Now()
		c, err := r.CompileModule(ctx, raw)
		s.CompileNS = time.Since(start).Nanoseconds()
		require.NoError(t, err)
		m, err := r.InstantiateModule(ctx, c, wazero.NewModuleConfig())
		require.NoError(t, err)
		if i == 0 {
			got, err := m.ExportedFunction("fac-ssa").Call(ctx, 5)
			s.FirstNS = time.Since(start).Nanoseconds()
			require.NoError(t, err)
			require.Equal(t, []uint64{120}, got)
		} else {
			got, err := m.ExportedFunction("used").Call(ctx, 2)
			s.FirstNS = time.Since(start).Nanoseconds()
			require.NoError(t, err)
			require.Equal(t, []uint64{0}, got)
			checkLoop(t, ctx, m.ExportedFunction("work").CallWithStack)
		}
		expected := map[string]int{}
		if i != 2 {
			for _, stage := range []string{"locate toolchain", "build compiler", "locate plugin dependencies", "compile IR", "link plugin", "open plugin"} {
				expected[stage] = 1
			}
		}
		require.Equal(t, expected, calls, phase)
		require.NoError(t, m.Close(ctx))
		require.NoError(t, c.Close(ctx))
		require.NoError(t, r.Close(ctx))
		var host, children syscall.Rusage
		require.NoError(t, syscall.Getrusage(syscall.RUSAGE_SELF, &host))
		require.NoError(t, syscall.Getrusage(syscall.RUSAGE_CHILDREN, &children))
		s.HostKiB, s.ChildKiB = host.Maxrss, children.Maxrss
		line, err := json.Marshal(s)
		require.NoError(t, err)
		fmt.Printf("GOENGINE_BUILD %s\n", line)
	}
}

func checkLoop(t *testing.T, ctx context.Context, call func(context.Context, []uint64) error) {
	stack := []uint64{4096, 123}
	want := uint32(stack[1])
	for range stack[0] {
		want = want*1664525 + 1013904223
	}
	require.NoError(t, call(ctx, stack))
	require.Equal(t, uint64(want), stack[0])
}
