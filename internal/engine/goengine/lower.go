//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"bytes"
	"context"
	"fmt"

	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/internal/leb128"
	"github.com/tetratelabs/wazero/internal/wasm"
)

// lowerModule consumes guest code after wasm.Module.Validate. Declaration
// indices, operand types, control nesting and immediates are already checked.
// Keep the supported subset explicit, including in unreachable instructions.
func lowerModule(m *wasm.Module, ensureTermination bool) ([]functionPlan, error) {
	return lowerModuleContext(context.Background(), m, ensureTermination)
}

func lowerModuleContext(ctx context.Context, m *wasm.Module, ensureTermination bool) ([]functionPlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := checkDeclarations(ctx, m); err != nil {
		return nil, err
	}
	if err := checkModuleBudget(m); err != nil {
		return nil, err
	}
	l := lowerer{ctx: ctx, module: m, poll: ensureTermination}
	if m.ImportFunctionCount != 0 {
		l.importTypes = make([]wasm.Index, 0, m.ImportFunctionCount)
		for i := range m.ImportSection {
			if i&1023 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			if imp := &m.ImportSection[i]; imp.Type == wasm.ExternTypeFunc {
				l.importTypes = append(l.importTypes, imp.DescFunc)
			}
		}
	}

	// Count with the same control-flow lowering used for emission. A single
	// br_table may need many landing pads, each moving multiple arguments.
	counts := make([]int, len(m.CodeSection))
	for i := range m.CodeSection {
		if err := l.function(i, nil); err != nil {
			return nil, err
		}
		counts[i] = l.count
	}
	if err := checkCompilerInputBudget(len(counts), l.total); err != nil {
		return nil, err
	}

	plans := make([]functionPlan, len(counts))
	l.total = 0
	for i, count := range counts {
		var code []instruction
		if count != 0 {
			code = make([]instruction, count)
		}
		if err := l.function(i, code); err != nil {
			return nil, err
		}
		plans[i] = l.plan
	}
	return plans, nil
}

// Check the declaration types without copying the full function index space
// via AllDeclarations before the module passes its size limits.
func checkDeclarations(ctx context.Context, m *wasm.Module) error {
	tables, tags, memory := len(m.TableSection) != 0, len(m.TagSection) != 0, m.MemorySection
	for i := range m.ImportSection {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		imp := &m.ImportSection[i]
		switch imp.Type {
		case wasm.ExternTypeTable:
			tables = true
		case wasm.ExternTypeTag:
			tags = true
		case wasm.ExternTypeMemory:
			memory = imp.DescMem
		}
	}
	switch {
	case tables || len(m.ElementSection) != 0:
		return fmt.Errorf("goengine: unsupported table or element segment")
	case tags:
		return fmt.Errorf("goengine: unsupported exception tag")
	case memory != nil && memory.IsShared:
		return fmt.Errorf("goengine: unsupported shared memory")
	}
	for i := range m.DataSection {
		if m.DataSection[i].IsPassive() {
			return fmt.Errorf("goengine: unsupported passive data segment %d", i)
		}
	}
	var index int
	for i := range m.ImportSection {
		imp := &m.ImportSection[i]
		if imp.Type == wasm.ExternTypeGlobal {
			if err := integerTypes(imp.DescGlobal.ValType); err != nil {
				return fmt.Errorf("goengine: global[%d]: %w", index, err)
			}
			index++
		}
	}
	for i := range m.GlobalSection {
		if err := integerTypes(m.GlobalSection[i].Type.ValType); err != nil {
			return fmt.Errorf("goengine: global[%d]: %w", index+i, err)
		}
	}
	for i := range m.TypeSection {
		t := &m.TypeSection[i]
		if t.RecGroupSize > 1 {
			return fmt.Errorf("goengine: unsupported recursive type group at type[%d]", i)
		}
		if err := integerTypes(t.Params...); err != nil {
			return fmt.Errorf("goengine: type[%d] parameter: %w", i, err)
		}
		if err := integerTypes(t.Results...); err != nil {
			return fmt.Errorf("goengine: type[%d] result: %w", i, err)
		}
	}
	return nil
}

func (l *lowerer) callee(index wasm.Index) *wasm.FunctionType {
	m := l.module
	if index < m.ImportFunctionCount {
		return &m.TypeSection[l.importTypes[index]]
	}
	return &m.TypeSection[m.FunctionSection[index-m.ImportFunctionCount]]
}

func (l *lowerer) function(i int, instructions []instruction) error {
	m := l.module
	l.index = int(m.ImportFunctionCount) + i
	code := &m.CodeSection[i]
	sig := &m.TypeSection[m.FunctionSection[i]]
	base := uint64(len(sig.Params)) + uint64(len(code.LocalTypes))
	slots := base + uint64(len(sig.Results))
	if slots > maxFunctionSlots {
		return fmt.Errorf("goengine: function[%d] frame slots exceed limit %d", l.index, maxFunctionSlots)
	}
	// Local declarations may represent very large runs of one type.
	// Reject the frame size before traversing the decoded local vector.
	if err := integerTypes(code.LocalTypes...); err != nil {
		return fmt.Errorf("goengine: function[%d] local: %w", l.index, err)
	}
	l.plan = functionPlan{
		Params: uint32(len(sig.Params)), Results: uint32(len(sig.Results)),
		Slots: uint32(slots), ResultBase: uint32(base), Code: instructions,
	}
	l.frames = append(l.frames[:0], controlFrame{base: l.plan.ResultBase, results: l.plan.Results})
	l.sp, l.live, l.lastLabel, l.count = l.plan.ResultBase, true, 0, 0
	l.body.Reset(code.Body)
	for n := 0; l.body.Len() > 0; n++ {
		if n&1023 == 0 {
			if err := l.ctx.Err(); err != nil {
				return err
			}
		}
		offset := len(code.Body) - l.body.Len()
		op, _ := l.body.ReadByte()
		if err := l.lower(op); err != nil {
			return fmt.Errorf("goengine: function[%d] offset %#x: %w", l.index, offset, err)
		}
		if l.budgetErr != nil {
			return l.budgetErr
		}
	}
	return nil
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
	ctx          context.Context
	index        int
	count, total int   // Emitted instructions in the current function and module.
	budgetErr    error // Stop lowering at the first failed stack change or emission.

	module      *wasm.Module
	importTypes []wasm.Index
	poll        bool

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
	if uint64(base)+uint64(out) > maxFunctionSlots {
		l.budgetErr = fmt.Errorf("goengine: function[%d] frame slots exceed limit %d", l.index, maxFunctionSlots)
		l.live = false
		return 0
	}
	l.sp = base + out
	l.plan.Slots = max(l.plan.Slots, l.sp)
	return base
}

// Check a known expansion before allocating branch-table targets or
// emitting multiple moves. Both counters are bounded before increment.
func (l *lowerer) canEmit(n uint32) bool {
	switch {
	case n > uint32(maxFunctionInstructions-l.count):
		l.budgetErr = fmt.Errorf("goengine: function[%d] instructions exceed limit %d", l.index, maxFunctionInstructions)
	case n > uint32(maxModuleInstructions-l.total):
		l.budgetErr = fmt.Errorf("goengine: module instructions exceed limit %d", maxModuleInstructions)
	default:
		return true
	}
	l.live = false
	return false
}

func (l *lowerer) emit(i instruction) {
	if !l.live || !l.canEmit(1) {
		return
	}
	if l.plan.Code != nil {
		l.plan.Code[l.count] = i
	}
	l.count++
	l.total++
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
		t, _, err := wasm.DecodeBlockType(l.module.TypeSection, &l.body, api.CoreFeatureMultiValue)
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
		return l.branchTable()
	case wasm.OpcodeReturn:
		l.branch(uint32(len(l.frames)-1), false)
	case wasm.OpcodeCall:
		idx := l.u32()
		if l.live {
			t := l.callee(idx)
			l.callback(op, idx, uint32(len(t.Params)), uint32(len(t.Results)))
		}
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
