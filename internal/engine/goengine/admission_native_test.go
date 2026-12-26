//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"sync"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/tetratelabs/wazero/internal/testing/require"
	"github.com/tetratelabs/wazero/internal/wasm"
)

func TestNativeInputIdentity(t *testing.T) {
	// Vary one field or boundary at a time, including high immediate bits.
	seen := map[wasm.ModuleID]bool{}
	add := func(plans ...functionPlan) {
		t.Helper()
		id := compilerInputID(plans)
		require.False(t, seen[id], "compiler input collision: %v", plans)
		seen[id] = true
	}
	add(functionPlan{})
	add(functionPlan{Params: 1})
	add(functionPlan{Results: 1})
	add(functionPlan{Slots: 1})
	add(functionPlan{ResultBase: 1})
	for _, inst := range []instruction{{}, {Op: opPoll}, {X: 1}, {Y: 1}, {D: 1}, {Imm: 1}, {Imm: 1<<63 | 1}} {
		add(functionPlan{Code: []instruction{inst}})
	}
	p := functionPlan{Code: []instruction{{}}}
	add(p, functionPlan{})
	add(functionPlan{}, p)
}

func TestNativePluginReservations(t *testing.T) {
	var count pluginBudget
	for range 256 {
		r, err := count.reserve()
		require.NoError(t, err)
		r.settle(1)
		r.refund() // No-op once loading starts.
	}
	_, err := count.reserve()
	require.Error(t, err)
	require.Contains(t, err.Error(), "process plugin count exceeds limit 256")
	checkUsage(t, &count, 256, 256)

	// The byte limit allows exactly 64 outstanding worst-case links.
	var size pluginBudget
	var wg sync.WaitGroup
	rs := make([]*pluginReservation, 128)
	errs := make([]error, len(rs))
	for i := range rs {
		wg.Go(func() { rs[i], errs[i] = size.reserve() })
	}
	wg.Wait()
	checkUsage(t, &size, 64, 512<<20)
	for i, r := range rs {
		if r == nil {
			require.Error(t, errs[i])
			require.Contains(t, errs[i].Error(), "process limit 536870912")
		} else {
			require.NoError(t, errs[i])
			r.refund()
		}
	}
	checkUsage(t, &size, 0, 0)
	r, err := size.reserve()
	require.NoError(t, err)
	r.refund()
	checkUsage(t, &size, 0, 0)
}

func TestNativePluginOpenAccounting(t *testing.T) {
	var budget pluginBudget
	dir := t.TempDir()
	lib := filepath.Join(dir, "guest.so")
	load := func(ctx context.Context) error {
		r, err := budget.reserve()
		require.NoError(t, err)
		defer r.refund()
		_, err = r.open(ctx, lib, 1)
		return err
	}
	ctx := t.Context()
	require.ErrorIs(t, load(ctx), os.ErrNotExist)
	require.NoError(t, os.WriteFile(lib, nil, 0o600))
	require.NoError(t, os.Truncate(lib, 8<<20+1))
	err := load(ctx)
	require.Error(t, err)
	require.Contains(t, err.Error(), "plugin file size 8388609 exceeds limit 8388608")
	checkUsage(t, &budget, 0, 0)

	// Exactly at the limit, a canceled job is still refundable. An actual
	// loader error consumes the full file size, even for a sparse file.
	require.NoError(t, os.Truncate(lib, 8<<20))
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.ErrorIs(t, load(canceled), context.Canceled)
	checkUsage(t, &budget, 0, 0)
	err = load(ctx)
	require.Error(t, err)
	require.Contains(t, err.Error(), "load plugin")
	checkUsage(t, &budget, 1, 8<<20)

	// Load a real plugin lacking Entries. Give every repetition a new
	// Go package identity to avoid a duplicate path in the runtime.
	lib = filepath.Join(dir, "other.so")
	src := fmt.Sprintf("package main\nvar Other = %d\n", admissionCases.Add(1))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "other.go"), []byte(src), 0o600))
	args := []string{"build", "-buildmode=plugin", "-ldflags=-w", "-o", lib}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, opt := range info.Settings {
			if (opt.Key == "-race" || opt.Key == "-trimpath") && opt.Value == "true" {
				args = append(args, opt.Key)
			}
		}
	}
	_, err = runTool(ctx, dir, "build plugin without Entries", "go", append(args, "other.go")...)
	require.NoError(t, err)
	stat, err := os.Stat(lib)
	require.NoError(t, err)
	err = load(ctx)
	require.Error(t, err)
	require.Contains(t, err.Error(), "bind plugin")
	checkUsage(t, &budget, 2, 8<<20+stat.Size())
}

func TestNativeToolCancellation(t *testing.T) {
	// Act as init only in an isolated test process. This lets us also
	// observe and reap the orphaned grandchild on hosts without an init.
	if os.Getenv("GOENGINE_TEST_SUBREAPER") == "" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestNativeToolCancellation$")
		cmd.Env = append(cmd.Environ(), "GOENGINE_TEST_SUBREAPER=1")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return
	}
	require.NoError(t, unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0))
	for _, tc := range []struct {
		name, action string
		want         error
	}{
		{"running leader", "wait", context.Canceled},
		{"exited leader", "exit 0", context.Canceled},
		{"inherited pipe timeout", "exit 0", exec.ErrWaitDelay},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkToolGroup(t, tc.action, tc.want)
		})
	}
}

func checkToolGroup(t *testing.T, action string, want error) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := runTool(ctx, dir, "test child", "/bin/sh", "-c",
			`sleep 120 & echo "$$ $!" > pids; `+action)
		done <- err
	}()
	var parent, child int
	waitForBuild(t, "tool and grandchild", func() bool {
		data, _ := os.ReadFile(filepath.Join(dir, "pids"))
		n, _ := fmt.Sscanf(string(data), "%d %d", &parent, &child)
		return n == 2
	})
	// Reap our own live orphan even if a regression leaves it running.
	defer func() {
		if pid, err := syscall.Wait4(child, nil, syscall.WNOHANG, nil); err == nil && pid == 0 {
			_ = syscall.Kill(child, syscall.SIGKILL)
			_, _ = syscall.Wait4(child, nil, 0, nil)
		}
	}()
	group, err := syscall.Getpgid(child)
	require.NoError(t, err)
	require.Equal(t, parent, group)
	if action == "exit 0" {
		// Wait until the grandchild is ours, so cancellation cannot race
		// the shell's exit. It still has both output descriptors open.
		waitForBuild(t, "grandchild adoption", func() bool {
			var info unix.Siginfo
			err := unix.Waitid(unix.P_PID, child, &info, unix.WNOHANG|unix.WNOWAIT|unix.WEXITED, nil)
			if err == unix.ECHILD || err == unix.EINTR {
				return false
			}
			require.NoError(t, err)
			return true
		})
	}
	if want == context.Canceled {
		cancel()
	}
	require.ErrorIs(t, buildResult(t, done), want)
	_, err = syscall.Wait4(parent, nil, syscall.WNOHANG, nil)
	require.ErrorIs(t, err, syscall.ECHILD) // runTool reaped the direct child.
	var status syscall.WaitStatus
	waitForBuild(t, "grandchild exit", func() bool {
		pid, err := syscall.Wait4(child, &status, syscall.WNOHANG, nil)
		require.NoError(t, err)
		return pid == child
	})
	require.Equal(t, syscall.SIGKILL, status.Signal())
}
