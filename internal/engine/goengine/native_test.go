//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"context"
	"errors"
	"math"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/tetratelabs/wazero/internal/wasm"
)

func TestNativeBodies(t *testing.T) {
	plans := []functionPlan{
		{Params: 2, Results: 1, Slots: 4, ResultBase: 2, Code: []instruction{
			{Op: opMove, D: 2, X: 0},
			{Op: wasm.OpcodeI32Const, D: 3, Imm: 1},
			{Op: opLabel, D: 1},
			{Op: wasm.OpcodeI32Add, D: 2, X: 2, Y: 3},
			{Op: wasm.OpcodeI32Sub, D: 1, X: 1, Y: 3},
			{Op: opJumpNonzero, D: 1, X: 1},
			{Op: opLabel, D: 2},
		}},
		{Results: 3, Slots: 3, ResultBase: 0, Code: []instruction{
			{Op: wasm.OpcodeI64Const, D: 0, Imm: math.MaxUint64},
			{Op: wasm.OpcodeI64Popcnt, D: 1, X: 0},
			{Op: wasm.OpcodeI64LtS, D: 2, X: 0, Y: 1},
			{Op: wasm.OpcodeI64DivS, D: 1, X: 1, Y: 0},
			{Op: wasm.OpcodeCall, Imm: 5, D: 2, X: 1, Y: 1},
		}},
	}
	f, err := compileNative(t.Context(), plans)
	if err != nil {
		t.Fatal(err)
	}
	name := runtime.FuncForPC(reflect.ValueOf(f[0]).Pointer()).Name()
	if !strings.HasPrefix(name, "wazero/goengine/p") || !strings.HasSuffix(name, ".guest0") {
		t.Fatalf("unexpected native function: %s", name)
	}
	frame := []uint64{math.MaxUint32, 4, 0, 0}
	f[0](frame, nil)
	if frame[2] != 3 {
		t.Fatalf("loop result = %d", frame[2])
	}
	var called bool
	f[1](frame, func(op uint32, imm uint64, slot uint32) {
		if op != uint32(wasm.OpcodeCall) || imm != 5 || slot != 2 {
			t.Fatalf("wrong callback (%d, %d, %d)", op, imm, slot)
		}
		if frame[slot] != 1 {
			t.Fatalf("input was not materialized before the call: %d", frame[slot])
		}
		frame[slot] = 42
		called = true
	})
	if !called || frame[1] != math.MaxUint64-63 || frame[2] != 42 {
		t.Fatalf("callback %t, frame %v", called, frame)
	}
}

func TestCompileNativeErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := compileNative(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled compile: %v", err)
	}
	t.Setenv("PATH", t.TempDir())
	plans := []functionPlan{{Slots: 7}}
	for range 2 {
		if _, err := compileNative(t.Context(), plans); err == nil || !strings.Contains(err.Error(), "goengine: locate toolchain") {
			t.Fatalf("missing Go tool: %v", err)
		}
	}
}

func TestNativeCompileConcurrent(t *testing.T) {
	// All callers of a given package path must observe the same plugin.
	plans := []functionPlan{{Results: 1, Slots: 1, Code: []instruction{
		{Op: wasm.OpcodeI64Const, Imm: 0xfedcba9876543210},
	}}}
	ctx := t.Context()
	start := make(chan struct{})
	entries := make([]uintptr, 12)
	var wg sync.WaitGroup
	for i := range entries {
		wg.Go(func() {
			<-start
			fs, err := compileNative(ctx, plans)
			if err != nil {
				t.Error(err)
				return
			}
			entries[i] = reflect.ValueOf(fs[0]).Pointer()
			frame := []uint64{0}
			fs[0](frame, nil)
			if frame[0] != plans[0].Code[0].Imm {
				t.Errorf("got %#x", frame[0])
			}
		})
	}
	close(start)
	wg.Wait()
	for i, entry := range entries {
		if entry == 0 || entry != entries[0] {
			t.Fatalf("caller %d got a different entry", i)
		}
	}
	// The process keeps loaded text even after a runtime has closed.
	t.Setenv("PATH", t.TempDir())
	if _, err := compileNative(ctx, plans); err != nil {
		t.Fatalf("reopened loaded plugin: %v", err)
	}
}

func TestNativeCompilerIsolation(t *testing.T) {
	count, bytes := processPlugins.usage()
	// Inject a deliberately invalid internal plan after the lowering boundary.
	// Even a compiler fatal error should only terminate the private worker.
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	_, err := compileNative(t.Context(), []functionPlan{{Code: []instruction{{Op: 0xff}}}})
	if err == nil || !strings.Contains(err.Error(), "goengine: compile IR") {
		t.Fatalf("bad plan: %v", err)
	}
	if files, err := os.ReadDir(tmp); err != nil || len(files) > 0 {
		t.Fatalf("compiler left files %v, %v", files, err)
	}
	checkUsage(t, &processPlugins, count, bytes)
	checkIdle(t)
}
