//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/internal/leb128"
	"github.com/tetratelabs/wazero/internal/testing/binaryencoding"
	"github.com/tetratelabs/wazero/internal/testing/require"
	"github.com/tetratelabs/wazero/internal/wasm"
)

func (p *pluginBudget) usage() (count int, bytes int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.count, p.bytes
}

func checkUsage(t *testing.T, p *pluginBudget, count int, bytes int64) {
	t.Helper()
	gotCount, gotBytes := p.usage()
	require.Equal(t, count, gotCount)
	require.Equal(t, bytes, gotBytes)
}

func waitForBuild(t *testing.T, what string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("timeout waiting for " + what)
		}
		time.Sleep(time.Millisecond)
	}
}

func buildWaiters[T any](g *buildGroup[T], key wasm.ModuleID) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if b := g.pending[key]; b != nil {
		return b.waiters
	}
	return 0
}

func checkIdle(t *testing.T) {
	t.Helper()
	require.Zero(t, len(compileSlots))
	require.Zero(t, len(compileJobs))
	moduleBuilds.mu.Lock()
	defer moduleBuilds.mu.Unlock()
	nativeBuilds.mu.Lock()
	defer nativeBuilds.mu.Unlock()
	require.Zero(t, len(moduleBuilds.pending))
	require.Zero(t, len(nativeBuilds.pending))
}

// Keep the plan cold even with -count or -shuffle in one process.
var admissionCases atomic.Int64

func admissionModule(t *testing.T, value int64, nop bool) *wasm.Module {
	t.Helper()
	body := append([]byte{wasm.OpcodeI64Const}, leb128.EncodeInt64(value)...)
	if nop {
		body = append(body, wasm.OpcodeNop)
	}
	m := &wasm.Module{
		TypeSection:     []wasm.FunctionType{{Results: []wasm.ValueType{wasm.ValueTypeI64}}},
		FunctionSection: []wasm.Index{0},
		CodeSection:     []wasm.Code{{Body: append(body, wasm.OpcodeEnd)}},
	}
	require.NoError(t, m.Validate(api.CoreFeaturesV2))
	m.AssignModuleID(binaryencoding.EncodeModule(m), nil, false)
	return m
}

// Pause the first tool at a FIFO. On release it execs the real Go binary,
// so successful requests must still compile, link, load and run the guest.
func pauseGoEnv(t *testing.T) (starts func() int, release func()) {
	t.Helper()
	tool, err := exec.LookPath("go")
	require.NoError(t, err)
	dir := t.TempDir()
	gate := filepath.Join(dir, "gate")
	require.NoError(t, syscall.Mkfifo(gate, 0o600))
	file, err := os.OpenFile(gate, os.O_RDWR, 0)
	require.NoError(t, err)
	t.Cleanup(func() { file.Close() })
	const script = `#!/bin/sh
set -eu
if [ "$1" = env ]; then
    echo "$$" >> "$TEST_GO_DIR/starts"
    read -r _ < "$TEST_GO_DIR/gate"
fi
exec "$TEST_GO_BIN" "$@"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go"), []byte(script), 0o700))
	t.Setenv("TEST_GO_DIR", dir)
	t.Setenv("TEST_GO_BIN", tool)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return func() int {
			b, err := os.ReadFile(filepath.Join(dir, "starts"))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			return strings.Count(string(b), "\n")
		}, func() {
			_, err := fmt.Fprintln(file, "resume")
			require.NoError(t, err)
		}
}

func startGuestBuild(wg *sync.WaitGroup, ctx context.Context, e wasm.Engine, m *wasm.Module) <-chan error {
	done := make(chan error, 1)
	wg.Go(func() { done <- e.CompileModule(ctx, m, nil, false) })
	return done
}

func buildResult(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(time.Minute):
		t.Fatal("compile did not return")
		return nil
	}
}

func TestEngineAdmissionSaturation(t *testing.T) {
	starts, _ := pauseGoEnv(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	one, two := NewEngine(ctx, api.CoreFeaturesV2, nil), NewEngine(ctx, api.CoreFeaturesV2, nil)
	defer one.Close()
	defer two.Close()
	count, bytes := processPlugins.usage()
	base := 0x100000000 + admissionCases.Add(100)
	first := admissionModule(t, base, false)
	a := startGuestBuild(&wg, ctx, one, first)
	b := startGuestBuild(&wg, ctx, two, admissionModule(t, base+1, false))
	waitForBuild(t, "two real processes", func() bool { return starts() == 2 })
	checkUsage(t, &processPlugins, count+2, bytes+2*(8<<20))

	var queued []<-chan error
	qctx, drop := context.WithCancel(ctx)
	defer drop()
	q := startGuestBuild(&wg, qctx, two, admissionModule(t, base+2, false))
	for i := int64(3); i < 34; i++ {
		queued = append(queued, startGuestBuild(&wg, ctx, two, admissionModule(t, base+i, false)))
	}
	waitForBuild(t, "full queue", func() bool { return len(compileJobs) == 34 })
	require.Equal(t, 2, len(compileSlots))
	overflow := admissionModule(t, base+34, false)
	err := buildResult(t, startGuestBuild(&wg, ctx, one, overflow))
	require.Error(t, err)
	require.Contains(t, err.Error(), "compilation queue full (limit 32 waiting, 2 running)")

	// The full queue must still admit another waiter on the first job.
	peerCtx, leave := context.WithCancel(ctx)
	defer leave()
	peer := startGuestBuild(&wg, peerCtx, two, admissionModule(t, base, false))
	waitForBuild(t, "duplicate module waiter", func() bool { return buildWaiters(&moduleBuilds, first.ID) == 2 })
	leave()
	require.ErrorIs(t, buildResult(t, peer), context.Canceled)
	drop()
	require.ErrorIs(t, buildResult(t, q), context.Canceled)
	require.Equal(t, 33, len(compileJobs))
	queued = append(queued, startGuestBuild(&wg, ctx, two, overflow))
	waitForBuild(t, "reused queue slot", func() bool { return len(compileJobs) == 34 })
	require.Equal(t, 2, starts())

	require.NoError(t, one.Close())
	require.ErrorIs(t, buildResult(t, a), errClosed)
	waitForBuild(t, "newly runnable job", func() bool { return starts() == 3 })
	require.Equal(t, 2, len(compileSlots))
	require.Equal(t, 33, len(compileJobs))
	checkUsage(t, &processPlugins, count+2, bytes+2*(8<<20))
	cancel()
	for _, done := range append(queued, b) {
		require.ErrorIs(t, buildResult(t, done), context.Canceled)
	}
	wg.Wait()
	checkIdle(t)
	checkUsage(t, &processPlugins, count, bytes)
	files, err := os.ReadDir(tmp)
	require.NoError(t, err)
	require.Zero(t, len(files))
	require.Zero(t, one.CompiledModuleCount())
	require.Zero(t, two.CompiledModuleCount())
}

func TestEngineAdmissionRetryAndSharing(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	one, two, three := NewEngine(ctx, api.CoreFeaturesV2, nil), NewEngine(ctx, api.CoreFeaturesV2, nil), NewEngine(ctx, api.CoreFeaturesV2, nil)
	defer one.Close()
	defer two.Close()
	defer three.Close()
	count, bytes := processPlugins.usage()
	value := 0x200000000 + admissionCases.Add(1)
	m, peer, other := admissionModule(t, value, false), admissionModule(t, value, false), admissionModule(t, value, true)
	require.Equal(t, m.ID, peer.ID)
	require.NotEqual(t, m.ID, other.ID)
	plans, err := lowerModule(m, false)
	require.NoError(t, err)
	id := compilerInputID(plans)
	path := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	err = one.CompileModule(ctx, m, nil, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "locate toolchain")
	checkIdle(t)
	checkUsage(t, &processPlugins, count, bytes)

	t.Setenv("PATH", path)
	starts, release := pauseGoEnv(t)
	leadCtx, leave := context.WithCancel(ctx)
	defer leave()
	a := startGuestBuild(&wg, leadCtx, one, m)
	waitForBuild(t, "compiler", func() bool { return starts() == 1 })
	b := startGuestBuild(&wg, ctx, two, peer)
	c := startGuestBuild(&wg, ctx, three, other)
	waitForBuild(t, "both levels of sharing", func() bool {
		return buildWaiters(&moduleBuilds, m.ID) == 2 && buildWaiters(&nativeBuilds, id) == 2
	})
	require.Equal(t, 2, len(compileJobs))
	checkUsage(t, &processPlugins, count+1, bytes+(8<<20))
	leave()
	require.ErrorIs(t, buildResult(t, a), context.Canceled)
	require.NoError(t, two.Close())
	require.ErrorIs(t, buildResult(t, b), errClosed)
	require.Equal(t, 1, len(compileJobs))
	require.Equal(t, 1, buildWaiters(&nativeBuilds, id))
	require.Zero(t, one.CompiledModuleCount())
	require.Zero(t, two.CompiledModuleCount())

	release()
	require.NoError(t, buildResult(t, c))
	require.Equal(t, 1, starts())
	checkIdle(t)
	after, size := processPlugins.usage()
	require.Equal(t, count+1, after)
	require.True(t, size > bytes && size-bytes <= 8<<20)
	instance := &wasm.ModuleInstance{Source: other}
	instance.Engine, err = three.NewModuleEngine(other, instance)
	require.NoError(t, err)
	three.DeleteCompiledModule(other)
	require.NoError(t, three.Close())
	got, err := instance.Engine.NewFunction(0).Call(ctx)
	require.NoError(t, err)
	require.Equal(t, []uint64{uint64(value)}, got)
	checkUsage(t, &processPlugins, after, size)

	// Reserve all remaining byte capacity, without loading more code. An
	// input miss must now be rejected before the first external tool.
	var held []*pluginReservation
	defer func() {
		for _, r := range held {
			r.refund()
		}
	}()
	for {
		r, err := processPlugins.reserve()
		if err != nil {
			require.Contains(t, err.Error(), "process limit 536870912")
			break
		}
		held = append(held, r)
	}
	t.Setenv("PATH", t.TempDir())
	err = one.CompileModule(ctx, admissionModule(t, -value, false), nil, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "process limit 536870912")
	require.Zero(t, one.CompiledModuleCount())

	// An exact plugin hit needs neither quota nor a toolchain. Deleting a
	// different handle or closing the engine cannot refund the mapped file.
	require.NoError(t, one.CompileModule(ctx, m, nil, false))
	require.NoError(t, one.CompileModule(ctx, peer, nil, false))
	one.DeleteCompiledModule(peer)
	one.DeleteCompiledModule(peer)
	_, err = one.NewModuleEngine(m, &wasm.ModuleInstance{Source: m})
	require.NoError(t, err)
	require.NoError(t, one.Close())
	checkUsage(t, &processPlugins, after+len(held), size+int64(len(held))*(8<<20))
	checkIdle(t)
}
