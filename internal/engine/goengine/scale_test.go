//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/internal/leb128"
	"github.com/tetratelabs/wazero/internal/testing/binaryencoding"
	"github.com/tetratelabs/wazero/internal/testing/require"
	"github.com/tetratelabs/wazero/internal/wasm"
	"github.com/tetratelabs/wazero/internal/wasm/binary"
)

type scaleCase struct {
	group  string
	copies int
	reject bool
}

// TestCompileScale checks the input generators and lowering in normal runs.
// GOENGINE_SCALE=1 go test -count=1 -tags=wazero_goengine -v -run '^TestCompileScale$' .
// also compiles each sample in a fresh process, with no function deduplication.
// This is not the original huge/hammer stress suite or guest execution coverage.
func TestCompileScale(t *testing.T) {
	mode := os.Getenv("GOENGINE_SCALE")
	cases := []scaleCase{
		{"repeated", 1, false}, {"repeated", 64, false}, {"repeated", 512, false}, {"repeated", 1024, true},
		{"distinct", 1, false}, {"distinct", 64, false}, {"distinct", 512, false}, {"distinct", 1024, true},
		{"moonbit", 1, false}, {"moonbit", 8, false}, {"moonbit", 32, false}, {"moonbit", 128, true},
	}
	if mode == "" {
		t.Log("input and lowering checks only; set GOENGINE_SCALE=1 to measure native compilation in fresh processes")
	}
	for _, tc := range cases {
		name := fmt.Sprintf("%s/%d", tc.group, tc.copies)
		if mode == name {
			measureScale(t, tc, true)
			return
		}
		if mode == "" || mode == "1" {
			t.Run(name, func(t *testing.T) {
				if mode == "" {
					measureScale(t, tc, false)
					return
				}
				exe, err := os.Executable()
				require.NoError(t, err)
				cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestCompileScale$", "-test.timeout=3m")
				cmd.Env = append(os.Environ(), "GOENGINE_SCALE="+name)
				out, err := cmd.CombinedOutput()
				require.NoError(t, err, "%s", out)
				line, _, _ := bytes.Cut(out, []byte("\n"))
				require.True(t, json.Valid(line), "sample output: %s", out)
				t.Logf("GOENGINE_SCALE %s", line)
			})
		}
	}
	if mode != "" && mode != "1" {
		t.Fatalf("unknown GOENGINE_SCALE sample %q", mode)
	}
}

func scaleInput(t *testing.T, tc scaleCase) []byte {
	t.Helper()
	if tc.group == "moonbit" {
		raw, err := os.ReadFile("../../../examples/goengine/testdata/limit.mvp.wasm")
		require.NoError(t, err)
		require.Equal(t, "b677d446ffa5d67ff5ba0ad7525dfc462a11703ad878396d9050e1a16d1480fb", fmt.Sprintf("%x", sha256.Sum256(raw)))
		if tc.copies == 1 {
			return raw // Unmodified checked-in MoonBit module.
		}
		m, err := binary.DecodeModule(raw, api.CoreFeaturesV2, wasm.MemoryLimitPages, false, false, false)
		require.NoError(t, err)
		// Append every function, preserving call targets in the original
		// block. These are enlarged modules for compilation, not new programs.
		funcs, code := m.FunctionSection, m.CodeSection
		for i := 1; i < tc.copies; i++ {
			m.FunctionSection = append(m.FunctionSection, funcs...)
			m.CodeSection = append(m.CodeSection, code...)
		}
		return binaryencoding.EncodeModule(m)
	}

	m := budgetModule(tc.copies, nil)
	m.TypeSection[0] = wasm.FunctionType{Params: []wasm.ValueType{wasm.ValueTypeI32}, Results: []wasm.ValueType{wasm.ValueTypeI32}}
	seen := map[string]bool{}
	for i := range m.CodeSection {
		// Every immediate is a two-byte signed LEB128 in both groups.
		add := int32(64)
		if tc.group == "distinct" {
			add += int32(i)
		}
		step := []byte{wasm.OpcodeLocalGet, 0, wasm.OpcodeI32Const}
		step = append(step, leb128.EncodeInt32(add)...)
		step = append(step, wasm.OpcodeI32Add, wasm.OpcodeLocalSet, 0)
		body := append(bytes.Repeat(step, 16), wasm.OpcodeLocalGet, 0, wasm.OpcodeEnd)
		require.Equal(t, 16*8+3, len(body))
		seen[string(body)] = true
		m.CodeSection[i].Body = body
	}
	if tc.group == "distinct" {
		require.Equal(t, tc.copies, len(seen))
	} else {
		require.Equal(t, 1, len(seen))
	}
	return binaryencoding.EncodeModule(m)
}

// Maxrss on Linux is in KiB. SELF includes fixture construction, decoding,
// validation, lowering and the loaded plugin in this single test process.
// CHILDREN is the largest waited-for child/descendant, not a sum or a
// simultaneous process-tree peak. Take both before the extra encoding probe.
func measureScale(t *testing.T, tc scaleCase, native bool) {
	t.Helper()
	raw := scaleInput(t, tc)
	start := time.Now()
	m, err := binary.DecodeModule(raw, api.CoreFeaturesV2, wasm.MemoryLimitPages, false, false, false)
	decode := time.Since(start)
	require.NoError(t, err)
	start = time.Now()
	err = m.Validate(api.CoreFeaturesV2)
	validate := time.Since(start)
	require.NoError(t, err)
	var bodyBytes int
	for i := range m.CodeSection {
		bodyBytes += len(m.CodeSection[i].Body)
	}

	var before, after runtime.MemStats
	if native {
		runtime.ReadMemStats(&before)
	}
	start = time.Now()
	plans, err := lowerModuleContext(t.Context(), m, false)
	lower := time.Since(start)
	if native {
		runtime.ReadMemStats(&after)
	}
	// Compare with one validated, lowered copy. An over-budget input
	// produces no plan, so distinguish its projection from emitted code.
	functions, projected := tc.copies, 65*tc.copies
	if tc.group == "moonbit" {
		functions, projected = 25*tc.copies, 970*tc.copies
	}
	require.Equal(t, functions, len(m.CodeSection))
	require.Equal(t, tc.reject, projected > maxModuleInstructions)
	var ops int
	if tc.reject {
		require.EqualError(t, err, "goengine: module instructions exceed limit 65536")
		require.Nil(t, plans)
	} else {
		require.NoError(t, err)
		require.Equal(t, len(m.CodeSection), len(plans))
		for i := range plans {
			ops += len(plans[i].Code)
		}
		require.Equal(t, projected, ops)
		require.NoError(t, checkPlanBudget(plans))
	}
	if !native {
		return
	}

	var compile, reject time.Duration
	diagnostic := ""
	calls, times := map[string]int{}, map[string]int64{}
	ctx := WithStageObserver(t.Context(), func(stage string, elapsed time.Duration) {
		calls[stage]++
		times[stage] += elapsed.Nanoseconds()
	})
	if tc.reject {
		diagnostic = err.Error()
		// Also check the actual engine path for any accidental tool launch.
		e := NewEngine(ctx, api.CoreFeaturesV2, nil)
		start = time.Now()
		err = e.CompileModule(ctx, m, nil, false)
		reject = time.Since(start)
		require.EqualError(t, err, diagnostic)
		require.NoError(t, e.Close())
		require.Zero(t, len(calls))
	} else {
		start = time.Now()
		entries, err := compileNative(ctx, plans)
		compile = time.Since(start)
		require.NoError(t, err)
		require.Equal(t, len(plans), len(entries))
		for _, stage := range []string{"locate toolchain", "build compiler", "locate plugin dependencies", "compile IR", "link plugin", "open plugin"} {
			require.Equal(t, 1, calls[stage], stage)
		}
	}
	count, pluginBytes := processPlugins.usage()
	var host, children syscall.Rusage
	require.NoError(t, syscall.Getrusage(syscall.RUSAGE_SELF, &host))
	require.NoError(t, syscall.Getrusage(syscall.RUSAGE_CHILDREN, &children))
	var jsonBytes int
	var marshal time.Duration
	if tc.reject {
		require.Zero(t, count)
		require.Zero(t, pluginBytes)
		require.Zero(t, children.Maxrss)
	} else {
		require.Equal(t, 1, count)
		require.True(t, pluginBytes > 0 && pluginBytes <= maxPluginBytes)
		// compileNative already includes a marshal. Time a separate probe
		// after capturing RSS, so neither this buffer nor a primed encoding
		// cache inflates the native compilation measurement.
		start = time.Now()
		data, err := json.Marshal(newCompilerInput(plans))
		marshal = time.Since(start)
		require.NoError(t, err)
		jsonBytes = len(data)
		require.True(t, jsonBytes <= maxCompilerInputBytes)
	}
	row := map[string]any{
		"group": tc.group, "copies": tc.copies, "sha256": fmt.Sprintf("%x", sha256.Sum256(raw)),
		"wasm_bytes": len(raw), "body_bytes": bodyBytes, "functions": len(m.CodeSection),
		"projected_ops": projected, "emitted_ops": ops, "json_bytes": jsonBytes, "plugin_bytes": pluginBytes,
		"decode_ns": decode.Nanoseconds(), "validate_ns": validate.Nanoseconds(),
		"lower_ns": lower.Nanoseconds(), "lower_alloc_bytes": after.TotalAlloc - before.TotalAlloc,
		"compile_native_ns": compile.Nanoseconds(), "marshal_probe_ns": marshal.Nanoseconds(),
		"locate_toolchain_ns": times["locate toolchain"], "build_compiler_ns": times["build compiler"],
		"locate_plugin_dependencies_ns": times["locate plugin dependencies"], "compile_ir_ns": times["compile IR"],
		"link_plugin_ns": times["link plugin"], "open_plugin_ns": times["open plugin"],
		"engine_reject_ns": reject.Nanoseconds(), "diagnostic": diagnostic,
		"host_peak_kib": host.Maxrss, "largest_child_peak_kib": children.Maxrss,
	}
	require.NoError(t, json.NewEncoder(os.Stdout).Encode(row))
}
