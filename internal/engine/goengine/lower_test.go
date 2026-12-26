//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"math"
	"testing"

	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/internal/testing/require"
	"github.com/tetratelabs/wazero/internal/wasm"
)

func lowerOne(t *testing.T, m *wasm.Module, poll bool) functionPlan {
	t.Helper()
	require.NoError(t, m.Validate(api.CoreFeaturesV2))
	plans, err := lowerModule(m, poll)
	require.NoError(t, err)
	require.Equal(t, 1, len(plans))
	return plans[0]
}

func TestLowerCallFrame(t *testing.T) {
	m := &wasm.Module{
		TypeSection: []wasm.FunctionType{
			{Params: []wasm.ValueType{wasm.ValueTypeI32}, Results: []wasm.ValueType{wasm.ValueTypeI64}},
			{Results: []wasm.ValueType{wasm.ValueTypeI32, wasm.ValueTypeI64}},
		},
		ImportSection:       []wasm.Import{{Module: "host", Name: "pair", Type: wasm.ExternTypeFunc, DescFunc: 1}},
		ImportFunctionCount: 1,
		MemorySection:       &wasm.Memory{Min: 1, Max: 1},
		FunctionSection:     []wasm.Index{0},
		CodeSection: []wasm.Code{{
			LocalTypes: []wasm.ValueType{wasm.ValueTypeI32},
			Body: []byte{
				wasm.OpcodeLocalGet, 0,
				wasm.OpcodeLocalTee, 1,
				wasm.OpcodeCall, 0,
				wasm.OpcodeI64Store8, 0, 0xff, 0xff, 0xff, 0xff, 0x0f,
				wasm.OpcodeI64Load, 1, 0xac, 0x02,
				wasm.OpcodeEnd,
			},
		}},
	}
	require.Equal(t, functionPlan{
		Params: 1, Results: 1, Slots: 5, ResultBase: 2,
		Code: []instruction{
			{Op: opMove, D: 2, X: 0},
			{Op: opMove, D: 1, X: 2},
			{Op: wasm.OpcodeCall, D: 3, Y: 2},
			{Op: wasm.OpcodeI64Store8, D: 3, X: 2, Imm: math.MaxUint32},
			{Op: wasm.OpcodeI64Load, D: 2, X: 1, Y: 1, Imm: 300},
		},
	}, lowerOne(t, m, false))
}

func TestLowerTypedSelect(t *testing.T) {
	// Consume both type immediates. The selected i64 overwrites the
	// first input and becomes the operand of the next instruction.
	m := &wasm.Module{
		TypeSection:     []wasm.FunctionType{{Results: []wasm.ValueType{wasm.ValueTypeI32}}},
		FunctionSection: []wasm.Index{0},
		MemorySection:   &wasm.Memory{Min: 1, Max: 1},
		CodeSection: []wasm.Code{{Body: []byte{
			wasm.OpcodeI64Const, 0x7f, wasm.OpcodeI64Const, 2, wasm.OpcodeMemorySize, 0,
			wasm.OpcodeTypedSelect, 1, 0x7e, wasm.OpcodeI32WrapI64,
			wasm.OpcodeMemoryGrow, 0, wasm.OpcodeEnd,
		}}},
	}
	require.Equal(t, functionPlan{Results: 1, Slots: 3, Code: []instruction{
		{Op: wasm.OpcodeI64Const, Imm: math.MaxUint64},
		{Op: wasm.OpcodeI64Const, D: 1, Imm: 2},
		{Op: wasm.OpcodeMemorySize, D: 2, Y: 1},
		{Op: wasm.OpcodeSelect, X: 0, Y: 1, Imm: 2},
		{Op: wasm.OpcodeI32WrapI64},
		{Op: wasm.OpcodeMemoryGrow, X: 1, Y: 1},
	}}, lowerOne(t, m, false))
}

func TestLowerBranchValues(t *testing.T) {
	// The taken branch returns (2, 3) and must move both values down by
	// one slot. On fallthrough, drop consumes 3 and the result is (1, 2).
	m := &wasm.Module{
		TypeSection: []wasm.FunctionType{{
			Params:  []wasm.ValueType{wasm.ValueTypeI32},
			Results: []wasm.ValueType{wasm.ValueTypeI32, wasm.ValueTypeI32},
		}},
		FunctionSection: []wasm.Index{0},
		CodeSection: []wasm.Code{{Body: []byte{
			wasm.OpcodeI32Const, 1, wasm.OpcodeI32Const, 2, wasm.OpcodeI32Const, 3,
			wasm.OpcodeLocalGet, 0, wasm.OpcodeBrIf, 0, wasm.OpcodeDrop, wasm.OpcodeEnd,
		}}},
	}
	p := lowerOne(t, m, false)
	require.Equal(t, uint32(5), p.Slots)
	require.Equal(t, []instruction{
		{Op: opJumpZero, D: 2, X: 4},
		{Op: opMove, D: 1, X: 2},
		{Op: opMove, D: 2, X: 3},
		{Op: opJump, D: 1},
		{Op: opLabel, D: 2},
		{Op: opLabel, D: 1},
	}, p.Code[4:])
}

func TestLowerLoopParameters(t *testing.T) {
	// The loop takes one argument and returns nothing. The back edge
	// replaces its old argument with the new one in slot 2.
	m := &wasm.Module{
		TypeSection:     []wasm.FunctionType{{Params: []wasm.ValueType{wasm.ValueTypeI32}}},
		FunctionSection: []wasm.Index{0},
		CodeSection: []wasm.Code{{Body: []byte{
			wasm.OpcodeI32Const, 0, wasm.OpcodeLoop, 0,
			wasm.OpcodeI32Const, 1, wasm.OpcodeLocalGet, 0, wasm.OpcodeBrIf, 0,
			wasm.OpcodeDrop, wasm.OpcodeDrop, wasm.OpcodeEnd, wasm.OpcodeEnd,
		}}},
	}
	plain := lowerOne(t, m, false)
	polled := lowerOne(t, m, true)
	require.Equal(t, instruction{Op: opLabel, D: 1}, polled.Code[1])
	require.Equal(t, instruction{Op: opPoll}, polled.Code[2])
	require.Equal(t, plain.Code[2:], polled.Code[3:])
	require.Equal(t, instruction{Op: opMove, D: 1, X: 2}, plain.Code[5])
	require.Equal(t, instruction{Op: opJump, D: 1}, plain.Code[6])
}

func TestLowerBranchTable(t *testing.T) {
	m := &wasm.Module{
		TypeSection: []wasm.FunctionType{{
			Params: []wasm.ValueType{wasm.ValueTypeI32}, Results: []wasm.ValueType{wasm.ValueTypeI32},
		}},
		FunctionSection: []wasm.Index{0},
		CodeSection: []wasm.Code{{Body: []byte{
			wasm.OpcodeI32Const, 9, wasm.OpcodeBlock, 0x7f,
			wasm.OpcodeI32Const, 8, wasm.OpcodeI32Const, 7, wasm.OpcodeLocalGet, 0,
			wasm.OpcodeBrTable, 3, 0, 1, 0, 1, wasm.OpcodeEnd, wasm.OpcodeI32Add, wasm.OpcodeEnd,
		}}},
	}
	p := lowerOne(t, m, false)
	// Cases 0 and 2 share a landing pad and leave (9, 7) for i32.add.
	// The other paths return 7 directly from the function.
	require.Equal(t, []instruction{
		{Op: opJumpEqual, D: 1, X: 4, Imm: 0},
		{Op: opJumpEqual, D: 2, X: 4, Imm: 1},
		{Op: opJumpEqual, D: 1, X: 4, Imm: 2},
		{Op: opMove, D: 1, X: 3},
		{Op: opJump, D: 3},
		{Op: opLabel, D: 1},
		{Op: opMove, D: 2, X: 3},
		{Op: opJump, D: 4},
		{Op: opLabel, D: 2},
		{Op: opMove, D: 1, X: 3},
		{Op: opJump, D: 3},
		{Op: opLabel, D: 4},
		{Op: wasm.OpcodeI32Add, D: 1, X: 1, Y: 2},
		{Op: opLabel, D: 3},
	}, p.Code[4:])
}

func TestLowerDeadPath(t *testing.T) {
	m := &wasm.Module{
		TypeSection: []wasm.FunctionType{{
			Params: []wasm.ValueType{wasm.ValueTypeI32}, Results: []wasm.ValueType{wasm.ValueTypeI32},
		}},
		FunctionSection: []wasm.Index{0},
		CodeSection: []wasm.Code{{Body: []byte{
			wasm.OpcodeLocalGet, 0, wasm.OpcodeIf, 0x7f,
			wasm.OpcodeI32Const, 0x7f, wasm.OpcodeReturn,
			// Decode the nested if, both of its arms and all immediates while dead.
			wasm.OpcodeIf, 0x40, wasm.OpcodeUnreachable, wasm.OpcodeBrTable, 1, 0, 0,
			wasm.OpcodeElse, wasm.OpcodeI64Const, 0xff, 0x00, wasm.OpcodeDrop, wasm.OpcodeEnd,
			wasm.OpcodeElse, wasm.OpcodeI32Const, 9, wasm.OpcodeEnd, wasm.OpcodeEnd,
		}}},
	}
	require.Equal(t, []instruction{
		{Op: opMove, D: 1},
		{Op: opJumpZero, D: 1, X: 1},
		{Op: wasm.OpcodeI32Const, D: 1, Imm: math.MaxUint32},
		{Op: opJump, D: 2},
		{Op: opLabel, D: 1},
		{Op: wasm.OpcodeI32Const, D: 1, Imm: 9},
		{Op: opLabel, D: 2},
	}, lowerOne(t, m, false).Code)
}

func TestLowerUnsupported(t *testing.T) {
	for _, tc := range []struct {
		want string
		m    *wasm.Module
	}{
		{"table", &wasm.Module{TableSection: []wasm.Table{{Type: wasm.ValueTypeFuncref}}}},
		{"shared memory", &wasm.Module{MemorySection: &wasm.Memory{IsShared: true, IsMaxEncoded: true}}},
		{"passive data", &wasm.Module{DataSection: []wasm.DataSegment{{Passive: true}}}},
		{"exception tag", &wasm.Module{TypeSection: []wasm.FunctionType{{}}, TagSection: []wasm.Tag{{}}}},
		{"externref", &wasm.Module{TypeSection: []wasm.FunctionType{{Params: []wasm.ValueType{wasm.ValueTypeExternref}}}}},
		{"v128", &wasm.Module{TypeSection: []wasm.FunctionType{{Results: []wasm.ValueType{wasm.ValueTypeV128}}}}},
		{"f64", &wasm.Module{
			TypeSection: []wasm.FunctionType{{}}, FunctionSection: []wasm.Index{0},
			CodeSection: []wasm.Code{{Body: []byte{
				wasm.OpcodeBlock, 0x7c, wasm.OpcodeUnreachable, wasm.OpcodeEnd, wasm.OpcodeDrop, wasm.OpcodeEnd,
			}}},
		}},
		{"f32", &wasm.Module{
			TypeSection: []wasm.FunctionType{{}}, FunctionSection: []wasm.Index{0},
			CodeSection: []wasm.Code{{Body: []byte{
				wasm.OpcodeUnreachable, wasm.OpcodeTypedSelect, 1, 0x7d, wasm.OpcodeDrop, wasm.OpcodeEnd,
			}}},
		}},
		{"memory.copy", &wasm.Module{
			TypeSection: []wasm.FunctionType{{}}, FunctionSection: []wasm.Index{0},
			MemorySection: &wasm.Memory{Min: 1, Max: 1},
			CodeSection: []wasm.Code{{Body: []byte{
				wasm.OpcodeReturn, wasm.OpcodeMiscPrefix, wasm.OpcodeMiscMemoryCopy, 0, 0, wasm.OpcodeEnd,
			}}},
		}},
		{"f32.const", &wasm.Module{
			TypeSection: []wasm.FunctionType{{}}, FunctionSection: []wasm.Index{0},
			CodeSection: []wasm.Code{{Body: []byte{
				wasm.OpcodeReturn, wasm.OpcodeF32Const, 0, 0, 0, 0, wasm.OpcodeDrop, wasm.OpcodeEnd,
			}}},
		}},
	} {
		t.Run(tc.want, func(t *testing.T) {
			require.NoError(t, tc.m.Validate(api.CoreFeaturesV2))
			plans, err := lowerModule(tc.m, false)
			require.Nil(t, plans)
			require.Error(t, err)
			require.Contains(t, err.Error(), "goengine")
			require.Contains(t, err.Error(), tc.want)
		})
	}
}
