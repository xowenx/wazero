//go:build wazero_goengine && linux && amd64 && cgo

package wazero_test

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/internal/testing/require"
)

// A guest calls a host, which holds a live Go stack frame from the plugin.
// Close the compiled handle, grow memory and collect the heap while suspended.
// The resumed guest must see its locals and the current instance state.
func TestGoEngineSuspendedCall(t *testing.T) {
	ctx := t.Context()
	r := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigGoCompiler())
	defer r.Close(ctx)
	entered, resume := make(chan struct{}), make(chan struct{})
	inc := func(x uint64) uint64 {
		close(entered)
		select {
		case <-resume:
		case <-ctx.Done():
		}
		return x + 1
	}
	write := func(ctx context.Context, m api.Module, x uint64) (uint64, uint32) {
		if !m.Memory().WriteUint64Le(65536, x) {
			panic("new memory page missing")
		}
		return x, m.Memory().Size()
	}
	_, err := r.NewHostModuleBuilder("host").
		NewFunctionBuilder().WithFunc(inc).Export("inc").
		NewFunctionBuilder().WithFunc(write).Export("write").
		Instantiate(ctx)
	require.NoError(t, err)
	compiled, err := r.CompileModule(ctx, goEngineSemantics)
	require.NoError(t, err)
	m, err := r.InstantiateModule(ctx, compiled, wazero.NewModuleConfig())
	require.NoError(t, err)

	stack := []uint64{5, 0}
	done := make(chan error, 1)
	go func() {
		done <- m.ExportedFunction("update").CallWithStack(ctx, stack)
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("call returned before reaching host: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("host callback did not start")
	}
	func() {
		defer close(resume)
		require.NoError(t, compiled.Close(ctx))
		_, ok := m.Memory().Grow(1)
		require.True(t, ok)
		runtime.GC()
	}()
	select {
	case err = <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("guest did not resume")
	}
	require.Equal(t, []uint64{47, 131072}, stack)
	got, ok := m.Memory().ReadUint64Le(65536)
	require.True(t, ok)
	require.Equal(t, uint64(47), got)
}

// This is an observation, not a scheduler latency assertion. The Wasm loop
// has a finite bound, no host calls, and termination polling is disabled.
func TestGoEngineScheduling(t *testing.T) {
	if testing.Short() {
		t.Skip("long arithmetic loop")
	}
	ctx := t.Context()
	r := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigGoCompiler())
	defer r.Close(ctx)
	m, err := r.Instantiate(ctx, moonBitMVP)
	require.NoError(t, err)
	work := m.ExportedFunction("work")
	const n = 120_000_000
	want := mixReference(n, 123)
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))

	type observation struct{ started, finished time.Duration }
	times := make(chan observation, 1)
	start := time.Now()
	time.AfterFunc(5*time.Millisecond, func() {
		began := time.Since(start)
		runtime.GC()
		times <- observation{began, time.Since(start)}
	})
	out, err := work.Call(ctx, n, 123)
	returned := time.Since(start)
	require.NoError(t, err)
	require.Equal(t, want, api.DecodeU32(out[0]))
	sample := <-times
	t.Logf("one P, timer start %v, GC complete %v, call returned %v, GC completed during call %t",
		sample.started, sample.finished, returned, sample.finished < returned)
}
