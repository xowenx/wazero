//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/internal/leb128"
	"github.com/tetratelabs/wazero/internal/testing/require"
	"github.com/tetratelabs/wazero/internal/wasm"
)

func budgetModule(functions int, body []byte) *wasm.Module {
	m := &wasm.Module{
		TypeSection:     []wasm.FunctionType{{}},
		FunctionSection: make([]wasm.Index, functions),
		CodeSection:     make([]wasm.Code, functions),
	}
	for i := range m.CodeSection {
		m.CodeSection[i].Body = body
	}
	return m
}

func checkLowerBudget(t *testing.T, m *wasm.Module, poll bool, wantError string) []functionPlan {
	t.Helper()
	require.NoError(t, m.Validate(api.CoreFeaturesV2))
	plans, err := lowerModuleContext(t.Context(), m, poll)
	if wantError != "" {
		require.Nil(t, plans)
		require.Error(t, err)
		require.Contains(t, err.Error(), "goengine:")
		require.Contains(t, err.Error(), wantError)
	} else {
		require.NoError(t, err)
		require.Equal(t, len(m.CodeSection), len(plans))
		require.NoError(t, checkPlanBudget(plans))
	}
	return plans
}

func TestLowerBudget(t *testing.T) {
	t.Run("defined functions only", func(t *testing.T) {
		m := budgetModule(maxModuleFunctions, []byte{wasm.OpcodeCall, 0, wasm.OpcodeEnd})
		m.ImportFunctionCount = 1
		m.ImportSection = []wasm.Import{{Module: "host", Name: "op", Type: wasm.ExternTypeFunc}}
		checkLowerBudget(t, m, false, "")
		m.FunctionSection = append(m.FunctionSection, 0)
		m.CodeSection = append(m.CodeSection, m.CodeSection[0])
		checkLowerBudget(t, m, false, "defined functions exceed limit 4096")
	})
	t.Run("import index", func(t *testing.T) {
		// Exercise the exact count guard without allocating two million imports.
		m := &wasm.Module{ImportFunctionCount: maxImportTypes}
		require.NoError(t, checkModuleBudget(m))
		m.ImportFunctionCount++
		require.EqualError(t, checkModuleBudget(m), "goengine: imported function type indices exceed limit 2097152")

		// Function indices skip global imports. Call an import and a local.
		m = budgetModule(1, []byte{wasm.OpcodeCall, 1, wasm.OpcodeDrop, wasm.OpcodeCall, 2, wasm.OpcodeEnd})
		m.TypeSection = append(m.TypeSection, wasm.FunctionType{Results: []wasm.ValueType{wasm.ValueTypeI32}})
		m.ImportFunctionCount, m.ImportGlobalCount = 2, 1
		m.ImportSection = []wasm.Import{
			{Module: "h", Name: "f", Type: wasm.ExternTypeFunc},
			{Module: "h", Name: "g", Type: wasm.ExternTypeGlobal, DescGlobal: wasm.GlobalType{ValType: wasm.ValueTypeI32}},
			{Module: "h", Name: "f2", Type: wasm.ExternTypeFunc, DescFunc: 1, IndexPerType: 1},
		}
		plans := checkLowerBudget(t, m, false, "")
		require.Equal(t, []instruction{{Op: wasm.OpcodeCall, Imm: 1, Y: 1}, {Op: wasm.OpcodeCall, Imm: 2}}, plans[0].Code)
	})
	t.Run("cumulative body bytes", func(t *testing.T) {
		half := append(bytes.Repeat([]byte{wasm.OpcodeNop}, maxModuleBodyBytes/2-1), wasm.OpcodeEnd)
		m := budgetModule(2, half)
		checkLowerBudget(t, m, false, "")
		m.CodeSection[0].Body = append([]byte{wasm.OpcodeNop}, half...)
		checkLowerBudget(t, m, false, "cumulative function body bytes exceed limit 1048576")
	})
	t.Run("function and module instructions", func(t *testing.T) {
		step := []byte{wasm.OpcodeI32Const, 0, wasm.OpcodeDrop}
		body := append(bytes.Repeat(step, maxFunctionInstructions), wasm.OpcodeEnd)
		m := budgetModule(maxModuleInstructions/maxFunctionInstructions, body)
		for _, plan := range checkLowerBudget(t, m, false, "") {
			require.Equal(t, maxFunctionInstructions, len(plan.Code))
			require.Equal(t, len(plan.Code), cap(plan.Code))
		}
		m.FunctionSection = append(m.FunctionSection, 0)
		m.CodeSection = append(m.CodeSection, wasm.Code{Body: append(step, wasm.OpcodeEnd)})
		checkLowerBudget(t, m, false, "module instructions exceed limit 65536")
		m.CodeSection[0].Body = append(step, body...)
		checkLowerBudget(t, m, false, "function[0] instructions exceed limit 16384")
	})
	t.Run("frame layout and live operands", func(t *testing.T) {
		m := budgetModule(1, []byte{wasm.OpcodeLocalGet, 0, wasm.OpcodeEnd})
		m.TypeSection[0].Params = []wasm.ValueType{wasm.ValueTypeI32}
		m.TypeSection[0].Results = []wasm.ValueType{wasm.ValueTypeI32}
		locals := make([]wasm.ValueType, maxFunctionSlots-1)
		for i := range locals {
			locals[i] = wasm.ValueTypeI64
		}
		m.CodeSection[0].LocalTypes = locals[1:]
		plans := checkLowerBudget(t, m, false, "")
		require.Equal(t, uint32(maxFunctionSlots), plans[0].Slots)
		m.CodeSection[0].LocalTypes = locals
		checkLowerBudget(t, m, false, "frame slots exceed limit 16384")
		m.CodeSection[0].LocalTypes = locals[1:]
		m.CodeSection[0].Body = []byte{wasm.OpcodeLocalGet, 0, wasm.OpcodeI32Const, 1, wasm.OpcodeI32Add, wasm.OpcodeEnd}
		checkLowerBudget(t, m, false, "frame slots exceed limit 16384")
		// The same operands in unreachable code consume no live slots.
		m.CodeSection[0].Body = append([]byte{wasm.OpcodeUnreachable}, m.CodeSection[0].Body...)
		checkLowerBudget(t, m, false, "")
	})
	t.Run("termination polls", func(t *testing.T) {
		body := bytes.Repeat([]byte{wasm.OpcodeLoop, 0x40, wasm.OpcodeEnd}, maxFunctionInstructions/2+1)
		m := budgetModule(1, append(body, wasm.OpcodeEnd))
		checkLowerBudget(t, m, false, "")
		checkLowerBudget(t, m, true, "instructions exceed limit 16384")
	})
	t.Run("br_table with overlapping multi-value moves", func(t *testing.T) {
		// Four operands, followed by the index. Cases share a landing
		// pad, but both it and the default slide down three result slots.
		const cases = maxFunctionInstructions - 15
		module := func(n int) *wasm.Module {
			body := bytes.Repeat([]byte{wasm.OpcodeI32Const, 0}, 5)
			body = append(body, wasm.OpcodeBrTable)
			body = append(body, leb128.EncodeUint32(uint32(n))...)
			body = append(body, make([]byte, n+1)...)
			m := budgetModule(1, append(body, wasm.OpcodeEnd))
			m.TypeSection[0].Results = []wasm.ValueType{wasm.ValueTypeI32, wasm.ValueTypeI32, wasm.ValueTypeI32}
			return m
		}
		plans := checkLowerBudget(t, module(cases), false, "")
		require.Equal(t, maxFunctionInstructions, len(plans[0].Code))
		checkLowerBudget(t, module(cases+1), false, "instructions exceed limit 16384")
		checkLowerBudget(t, module(maxFunctionInstructions), false, "instructions exceed limit 16384")

		// Just one table entry, but two slides of 5,500 values exceed
		// the instruction budget well before exhausting the frame.
		const results = 5500
		body := bytes.Repeat([]byte{wasm.OpcodeI32Const, 0}, results+2)
		m := budgetModule(1, append(body, wasm.OpcodeBrTable, 1, 0, 0, wasm.OpcodeEnd))
		m.TypeSection[0].Results = make([]wasm.ValueType, results)
		for i := range m.TypeSection[0].Results {
			m.TypeSection[0].Results[i] = wasm.ValueTypeI32
		}
		checkLowerBudget(t, m, false, "instructions exceed limit 16384")
	})
}

func TestLowerBudgetDiagnostics(t *testing.T) {
	bad := []byte{
		wasm.OpcodeUnreachable, wasm.OpcodeBlock, 0x40, wasm.OpcodeEnd,
		wasm.OpcodeF32Const, 0, 0, 0, 0, wasm.OpcodeDrop, wasm.OpcodeEnd,
	}
	m := budgetModule(maxModuleFunctions+1, []byte{wasm.OpcodeEnd})
	m.CodeSection[maxModuleFunctions].Body = bad
	checkLowerBudget(t, m, false, "defined functions exceed limit 4096")
	m.TableSection = []wasm.Table{{Type: wasm.ValueTypeFuncref}}
	checkLowerBudget(t, m, false, "unsupported table or element")
	m.TableSection = nil
	m.ImportTableCount = 1
	m.ImportSection = []wasm.Import{{Module: "h", Name: "t", Type: wasm.ExternTypeTable, DescTable: wasm.Table{Type: wasm.ValueTypeFuncref}}}
	checkLowerBudget(t, m, false, "unsupported table or element")
	m = budgetModule(1, append(bytes.Repeat([]byte{wasm.OpcodeI32Const, 0, wasm.OpcodeDrop}, maxFunctionInstructions+1), bad...))
	checkLowerBudget(t, m, false, "instructions exceed limit 16384")
	m.CodeSection[0].Body = bad
	checkLowerBudget(t, m, false, "f32.const")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	plans, err := lowerModuleContext(ctx, m, false)
	require.Nil(t, plans)
	require.ErrorIs(t, err, context.Canceled)
}

// Cancel at a deterministic poll inside one large function. Avoid racing
// a wall-clock timeout against the speed of the machine running the test.
type cancelDuringLowering struct {
	context.Context
	cancel context.CancelFunc
	polls  int
}

func (c *cancelDuringLowering) Err() error {
	c.polls++
	if c.polls == 3 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestLowerCancellation(t *testing.T) {
	table := append([]byte{wasm.OpcodeI32Const, 0, wasm.OpcodeBrTable}, leb128.EncodeUint32(4096)...)
	table = append(table, make([]byte, 4097)...)
	for _, body := range [][]byte{table, bytes.Repeat([]byte{wasm.OpcodeNop}, 4096)} {
		m := budgetModule(1, append(body, wasm.OpcodeEnd))
		require.NoError(t, m.Validate(api.CoreFeaturesV2))
		ctx, cancel := context.WithCancel(t.Context())
		l := lowerer{module: m, ctx: &cancelDuringLowering{Context: ctx, cancel: cancel}}
		err := l.function(0, nil)
		cancel()
		require.ErrorIs(t, err, context.Canceled)
		require.True(t, l.body.Len() > 0 && l.body.Len() < len(body))
	}
}

func TestPlanBudget(t *testing.T) {
	ops := make([]instruction, maxFunctionInstructions+1)
	for _, tc := range []struct {
		plans []functionPlan
		want  string
	}{
		{make([]functionPlan, maxModuleFunctions+1), "defined functions exceed limit 4096"},
		{[]functionPlan{{Code: ops}}, "instructions exceed limit 16384"},
		{[]functionPlan{{Slots: maxFunctionSlots + 1}}, "frame slots exceed limit 16384"},
		{[]functionPlan{{ResultBase: math.MaxUint32, Results: 1}}, "frame slots exceed limit 16384"},
		{[]functionPlan{
			{Code: ops[1:]}, {Code: ops[1:]}, {Code: ops[1:]}, {Code: ops[1:]}, {Code: ops[:1]},
		}, "module instructions exceed limit 65536"},
	} {
		err := checkPlanBudget(tc.plans)
		require.Error(t, err)
		require.Contains(t, err.Error(), tc.want)
	}
	l := lowerer{live: true, sp: 1}
	l.stack(0, math.MaxUint32)
	require.Error(t, l.budgetErr)
}

func TestCompilerInputBudget(t *testing.T) {
	for _, tc := range []struct {
		value any
		limit int
	}{
		{instruction{Op: math.MaxUint8, D: math.MaxUint32, X: math.MaxUint32, Y: math.MaxUint32, Imm: math.MaxUint64}, jsonInstructionBytes},
		{functionPlan{Params: math.MaxUint32, Results: math.MaxUint32, Slots: math.MaxUint32, ResultBase: math.MaxUint32}, jsonFunctionBytes},
	} {
		data, err := json.Marshal(tc.value)
		require.NoError(t, err)
		require.Equal(t, tc.limit, len(data)+1)
	}
	data, err := json.Marshal(newCompilerInput(nil))
	require.NoError(t, err)
	require.True(t, len(data) <= jsonHeaderBytes)
	// Current op/function caps are tighter than even the worst-case encoding.
	require.NoError(t, checkCompilerInputBudget(maxModuleFunctions, maxModuleInstructions))
	n := (maxCompilerInputBytes - jsonHeaderBytes - jsonFunctionBytes) / jsonInstructionBytes
	require.NoError(t, checkCompilerInputBudget(1, n))
	for _, counts := range [][2]int{{1, n + 1}, {math.MaxInt, 0}, {0, math.MaxInt}} {
		require.EqualError(t, checkCompilerInputBudget(counts[0], counts[1]), "goengine: compiler input bytes exceed limit 8388608")
	}
}

func TestBudgetRejectionStartsNoTools(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("TOOL_MARKER", filepath.Join(dir, "started"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go"), []byte("#!/bin/sh\necho started > \"$TOOL_MARKER\"\nexit 1\n"), 0o700))
	ctx := t.Context()
	e := NewEngine(ctx, api.CoreFeaturesV2, nil)
	defer e.Close()
	m := budgetModule(maxModuleFunctions+1, []byte{wasm.OpcodeEnd})
	require.NoError(t, m.Validate(api.CoreFeaturesV2))
	require.EqualError(t, e.CompileModule(ctx, m, nil, false), "goengine: defined functions exceed limit 4096")
	require.Zero(t, e.CompiledModuleCount())
	_, err := compileNative(ctx, make([]functionPlan, maxModuleFunctions+1))
	require.EqualError(t, err, "goengine: defined functions exceed limit 4096")
	_, err = os.Stat(os.Getenv("TOOL_MARKER"))
	require.ErrorIs(t, err, os.ErrNotExist)
}
