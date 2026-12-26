//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"bytes"
	"fmt"

	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/internal/leb128"
	"github.com/tetratelabs/wazero/internal/wasm"
)

// lowerModule consumes guest code after wasm.Module.Validate. Declaration
// indices, operand types, control nesting and immediates are already checked.
// Keep the supported subset explicit, including in unreachable instructions.
func lowerModule(m *wasm.Module, ensureTermination bool) ([]functionPlan, error) {
	funcs, globals, memory, tables, tags, err := m.AllDeclarations()
	if err != nil {
		return nil, fmt.Errorf("goengine: %w", err)
	}
	switch {
	case len(tables) != 0 || len(m.ElementSection) != 0:
		return nil, fmt.Errorf("goengine: unsupported table or element segment")
	case len(tags) != 0:
		return nil, fmt.Errorf("goengine: unsupported exception tag")
	case memory != nil && memory.IsShared:
		return nil, fmt.Errorf("goengine: unsupported shared memory")
	}
	for i := range m.DataSection {
		if m.DataSection[i].IsPassive() {
			return nil, fmt.Errorf("goengine: unsupported passive data segment %d", i)
		}
	}
	for i, g := range globals {
		if err := integerTypes(g.ValType); err != nil {
			return nil, fmt.Errorf("goengine: global[%d]: %w", i, err)
		}
	}
	for i := range m.TypeSection {
		t := &m.TypeSection[i]
		if t.RecGroupSize > 1 {
			return nil, fmt.Errorf("goengine: unsupported recursive type group at type[%d]", i)
		}
		if err := integerTypes(t.Params...); err != nil {
			return nil, fmt.Errorf("goengine: type[%d] parameter: %w", i, err)
		}
		if err := integerTypes(t.Results...); err != nil {
			return nil, fmt.Errorf("goengine: type[%d] result: %w", i, err)
		}
	}

	plans := make([]functionPlan, len(m.CodeSection))
	for i := range m.CodeSection {
		index := m.ImportFunctionCount + uint32(i)
		code := &m.CodeSection[i]
		if err := integerTypes(code.LocalTypes...); err != nil {
			return nil, fmt.Errorf("goengine: function[%d] local: %w", index, err)
		}
		sig := &m.TypeSection[funcs[index]]
		base := uint32(len(sig.Params) + len(code.LocalTypes))
		results := uint32(len(sig.Results))
		l := lowerer{
			types:  m.TypeSection,
			funcs:  funcs,
			poll:   ensureTermination,
			plan:   functionPlan{Params: uint32(len(sig.Params)), Results: results, Slots: base + results, ResultBase: base},
			frames: []controlFrame{{base: base, results: results}},
			sp:     base,
			live:   true,
		}
		l.body.Reset(code.Body)
		for l.body.Len() > 0 {
			offset := len(code.Body) - l.body.Len()
			op, _ := l.body.ReadByte()
			if err := l.lower(op); err != nil {
				return nil, fmt.Errorf("goengine: function[%d] offset %#x: %w", index, offset, err)
			}
		}
		plans[i] = l.plan
	}
	return plans, nil
}

func integerTypes(types ...wasm.ValueType) error {
	for _, t := range types {
		if t != wasm.ValueTypeI32 && t != wasm.ValueTypeI64 {
			return fmt.Errorf("unsupported value type %s", wasm.ValueTypeName(t))
		}
	}
	return nil
}

type lowerer struct {
	types []wasm.FunctionType
	funcs []wasm.Index // Type indices for both imported and defined functions.
	poll  bool

	plan      functionPlan
	body      bytes.Reader
	frames    []controlFrame
	lastLabel uint32
	sp        uint32 // First free slot in a live frame.
	live      bool   // False after a trap or unconditional branch until a reachable label.
}

func (l *lowerer) u32() uint32 {
	v, _, _ := leb128.DecodeUint32(&l.body)
	return v
}

// stack returns the first input slot. Outputs overwrite inputs, including
// the argument/result area for a call. Dead paths have a polymorphic stack
// and are decoded without touching the slot count.
func (l *lowerer) stack(in, out uint32) uint32 {
	if !l.live {
		return 0
	}
	base := l.sp - in
	l.sp = base + out
	l.plan.Slots = max(l.plan.Slots, l.sp)
	return base
}

func (l *lowerer) emit(i instruction) {
	if l.live {
		l.plan.Code = append(l.plan.Code, i)
	}
}

// Record the argument range the callback reads and the result range it
// writes. Other operands can stay in Go locals across the call.
func (l *lowerer) callback(op wasm.Opcode, imm uint32, in, out uint32) {
	l.emit(instruction{Op: op, Imm: uint64(imm), D: l.stack(in, out), X: in, Y: out})
}

func (l *lowerer) lower(op wasm.Opcode) error {
	switch op {
	case wasm.OpcodeNop:
	case wasm.OpcodeUnreachable:
		l.emit(instruction{Op: op})
		l.live = false
	case wasm.OpcodeBlock, wasm.OpcodeLoop, wasm.OpcodeIf:
		// Validation already checked the runtime's multi-value feature gate.
		t, _, err := wasm.DecodeBlockType(l.types, &l.body, api.CoreFeatureMultiValue)
		if err != nil {
			return err
		}
		// An inline result type need not occur in the module's type section.
		if len(t.Results) == 1 {
			if err := integerTypes(t.Results[0]); err != nil {
				return err
			}
		}
		l.openBlock(op, t)
	case wasm.OpcodeElse:
		l.elseBlock()
	case wasm.OpcodeEnd:
		l.closeBlock()
	case wasm.OpcodeBr, wasm.OpcodeBrIf:
		l.branch(l.u32(), op == wasm.OpcodeBrIf)
	case wasm.OpcodeBrTable:
		l.branchTable()
	case wasm.OpcodeReturn:
		l.branch(uint32(len(l.frames)-1), false)
	case wasm.OpcodeCall:
		idx := l.u32()
		t := &l.types[l.funcs[idx]]
		l.callback(op, idx, uint32(len(t.Params)), uint32(len(t.Results)))
	case wasm.OpcodeDrop:
		l.stack(1, 0)
	case wasm.OpcodeSelect, wasm.OpcodeTypedSelect:
		if op == wasm.OpcodeTypedSelect {
			l.u32() // Validated vector length of one.
			t, _ := l.body.ReadByte()
			if err := integerTypes(wasm.ValueType(t)); err != nil {
				return err
			}
		}
		d := l.stack(3, 1)
		l.emit(instruction{Op: wasm.OpcodeSelect, D: d, X: d, Y: d + 1, Imm: uint64(d + 2)})
	case wasm.OpcodeLocalGet:
		l.emit(instruction{Op: opMove, D: l.stack(0, 1), X: l.u32()})
	case wasm.OpcodeLocalSet, wasm.OpcodeLocalTee:
		var keep uint32
		if op == wasm.OpcodeLocalTee {
			keep = 1
		}
		l.emit(instruction{Op: opMove, D: l.u32(), X: l.stack(1, keep)})
	case wasm.OpcodeGlobalGet:
		l.callback(op, l.u32(), 0, 1)
	case wasm.OpcodeGlobalSet:
		l.callback(op, l.u32(), 1, 0)
	case wasm.OpcodeMemorySize, wasm.OpcodeMemoryGrow:
		l.u32() // Reserved memory index.
		var in uint32
		if op == wasm.OpcodeMemoryGrow {
			in = 1
		}
		l.callback(op, 0, in, 1)
	case wasm.OpcodeI32Const:
		v, _, _ := leb128.DecodeInt32(&l.body)
		l.emit(instruction{Op: op, D: l.stack(0, 1), Imm: uint64(uint32(v))})
	case wasm.OpcodeI64Const:
		v, _, _ := leb128.DecodeInt64(&l.body)
		l.emit(instruction{Op: op, D: l.stack(0, 1), Imm: uint64(v)})
	default:
		switch {
		case op == wasm.OpcodeI32Load, op == wasm.OpcodeI64Load,
			wasm.OpcodeI32Load8S <= op && op <= wasm.OpcodeI64Load32U:
			l.u32() // Alignment is a hint.
			l.callback(op, l.u32(), 1, 1)
		case op == wasm.OpcodeI32Store, op == wasm.OpcodeI64Store,
			wasm.OpcodeI32Store8 <= op && op <= wasm.OpcodeI64Store32:
			l.u32()
			l.callback(op, l.u32(), 2, 0)
		case op == wasm.OpcodeI32Eqz, op == wasm.OpcodeI64Eqz,
			wasm.OpcodeI32Clz <= op && op <= wasm.OpcodeI32Popcnt,
			wasm.OpcodeI64Clz <= op && op <= wasm.OpcodeI64Popcnt,
			op == wasm.OpcodeI32WrapI64, op == wasm.OpcodeI64ExtendI32S, op == wasm.OpcodeI64ExtendI32U,
			wasm.OpcodeI32Extend8S <= op && op <= wasm.OpcodeI64Extend32S:
			d := l.stack(1, 1)
			l.emit(instruction{Op: op, D: d, X: d})
		case wasm.OpcodeI32Eq <= op && op <= wasm.OpcodeI32GeU,
			wasm.OpcodeI64Eq <= op && op <= wasm.OpcodeI64GeU,
			wasm.OpcodeI32Add <= op && op <= wasm.OpcodeI32Rotr,
			wasm.OpcodeI64Add <= op && op <= wasm.OpcodeI64Rotr:
			d := l.stack(2, 1)
			l.emit(instruction{Op: op, D: d, X: d, Y: d + 1})
		default:
			return l.unsupported(op)
		}
	}
	return nil
}

// Include the operation itself in diagnostics for prefixed instructions
// such as memory.copy, which all share a single opcode in the first byte.
func (l *lowerer) unsupported(op wasm.Opcode) error {
	name := wasm.InstructionName(op)
	switch op {
	case wasm.OpcodeMiscPrefix:
		name = wasm.MiscInstructionName(byte(l.u32()))
	case wasm.OpcodeVecPrefix:
		name = wasm.VectorInstructionName(byte(l.u32()))
	case wasm.OpcodeAtomicPrefix:
		name = wasm.AtomicInstructionName(byte(l.u32()))
	case wasm.OpcodeTailCallReturnCall, wasm.OpcodeTailCallReturnCallIndirect:
		name = wasm.TailCallInstructionName(op)
	}
	if name == "" {
		return fmt.Errorf("unsupported opcode %#x", op)
	}
	return fmt.Errorf("unsupported opcode %#x (%s)", op, name)
}
