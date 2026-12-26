//go:build ignore

// This file is compiled inside cmd/compile/internal/noder by writeOverlay.
// The overlay appends the shared plan.go records to this translation unit.
package noder

import (
	"encoding/json"
	"fmt"
	"go/constant"
	"os"
	"strings"

	"cmd/compile/internal/ir"
	"cmd/compile/internal/typecheck"
	"cmd/compile/internal/types"
	"cmd/internal/src"
)

// installWasmIR runs after the compiler knows the plugin declarations, before
// reading function bodies. Only the guest functions receive synthetic bodies.
// The standard Go frontend processes the entry table and math/bits helpers.
func installWasmIR() {
	data, err := os.ReadFile("plans.json")
	if err != nil {
		panic(err)
	}
	var input compilerInput
	if err := json.Unmarshal(data, &input); err != nil {
		panic(err)
	}
	funcs := make(map[string]*ir.Func)
	for _, fn := range typecheck.Target.Funcs {
		funcs[ir.FuncName(fn)] = fn
	}
	for i, plan := range input.Functions {
		fn := funcs[fmt.Sprintf("guest%d", i)]
		pri, ok := bodyReader[fn]
		if !ok {
			panic(fmt.Sprintf("missing body reader for guest%d", i))
		}
		pri.synthetic = func(pos src.XPos, r *reader) {
			args := r.syntheticArgs()
			b := wasmBuilder{pos: pos, frame: args[0], host: args[1], helpers: funcs}
			b.initialize(r.curfn, plan)
			for _, inst := range plan.Code {
				b.emit(inst, input.Names[inst.Op])
			}
			b.store(plan.ResultBase, plan.Results)
			b.stmt(ir.NewReturnStmt(pos, nil))
			r.curfn.Endlineno = pos
			r.curfn.Body = b.body
		}
		bodyReader[fn] = pri
	}
}

type wasmBuilder struct {
	pos         src.XPos
	frame, host ir.Node
	helpers     map[string]*ir.Func
	body        ir.Nodes
	locals      []*ir.Name
}

func (b *wasmBuilder) stmt(s ir.Node) { b.body.Append(typecheck.Stmt(s)) }

func (b *wasmBuilder) lit(n uint64) ir.Node {
	return ir.NewBasicLit(b.pos, types.Types[types.TUINT64], constant.MakeUint64(n))
}

// Go's SSA builder can promote scalar temporaries to registers across
// branches and loops. Bound IR growth for large, sparse Wasm frames by
// leaving those frames in the provided slice.
func (b *wasmBuilder) initialize(fn *ir.Func, plan functionPlan) {
	if plan.Slots > 64 {
		return
	}
	b.locals = make([]*ir.Name, plan.Slots)
	for i := range plan.Slots {
		b.locals[i] = typecheck.TempAt(b.pos, fn, types.Types[types.TUINT64])
		value := b.lit(0)
		if i < plan.Params {
			value = b.frameSlot(i)
		}
		b.stmt(b.set(i, value))
	}
}

func (b *wasmBuilder) store(start, count uint32) {
	if b.locals != nil {
		for i := start; i < start+count; i++ {
			b.stmt(ir.NewAssignStmt(b.pos, b.frameSlot(i), b.locals[i]))
		}
	}
}

func (b *wasmBuilder) slot(n uint32) ir.Node {
	if b.locals != nil {
		return b.locals[n]
	}
	return b.frameSlot(n)
}

func (b *wasmBuilder) frameSlot(n uint32) ir.Node {
	return typecheck.Expr(ir.NewIndexExpr(b.pos, b.frame, ir.NewInt(b.pos, int64(n))))
}

func (b *wasmBuilder) set(d uint32, v ir.Node) ir.Node {
	return ir.NewAssignStmt(b.pos, b.slot(d), v)
}

func (b *wasmBuilder) binary(op ir.Op, x, y ir.Node) ir.Node {
	return typecheck.Expr(ir.NewBinaryExpr(b.pos, op, x, y))
}

func (b *wasmBuilder) hostCall(op byte, imm uint64, slot uint32) ir.Node {
	return typecheck.Call(b.pos, b.host, []ir.Node{
		ir.NewInt(b.pos, int64(op)), b.lit(imm), ir.NewInt(b.pos, int64(slot)),
	}, false)
}

func (b *wasmBuilder) trapIf(cond ir.Node, op byte) {
	body := []ir.Node{b.hostCall(op, 0, 0), ir.NewReturnStmt(b.pos, nil)}
	b.stmt(ir.NewIfStmt(b.pos, cond, body, nil))
}

func (b *wasmBuilder) choose(d uint32, cond, yes, no ir.Node) {
	b.stmt(ir.NewIfStmt(b.pos, cond, []ir.Node{b.set(d, yes)}, []ir.Node{b.set(d, no)}))
}

func (b *wasmBuilder) emit(in instruction, name string) {
	switch in.Op {
	case opMove:
		b.stmt(b.set(in.D, b.slot(in.X)))
		return
	case opLabel, opJump, opJumpZero, opJumpNonzero, opJumpEqual:
		label := types.LocalPkg.Lookup(fmt.Sprintf(".wasm%d", in.D))
		if in.Op == opLabel {
			b.stmt(ir.NewLabelStmt(b.pos, label))
			return
		}
		br := ir.NewBranchStmt(b.pos, ir.OGOTO, label)
		if in.Op == opJump {
			b.stmt(br)
			return
		}
		op, v := ir.OEQ, uint64(0)
		if in.Op == opJumpNonzero {
			op = ir.ONE
		} else if in.Op == opJumpEqual {
			v = in.Imm
		}
		cond := b.binary(op, b.slot(in.X), b.lit(v))
		b.stmt(ir.NewIfStmt(b.pos, cond, []ir.Node{br}, nil))
		return
	case opPoll:
		b.stmt(b.hostCall(in.Op, 0, 0))
		return
	}

	switch name {
	case "unreachable":
		b.stmt(b.hostCall(in.Op, 0, 0))
		b.stmt(ir.NewReturnStmt(b.pos, nil))
	case "call", "global.get", "global.set", "memory.size", "memory.grow",
		"i32.load", "i32.load8_u", "i32.load8_s", "i32.load16_u", "i32.load16_s",
		"i64.load", "i64.load8_u", "i64.load8_s", "i64.load16_u", "i64.load16_s", "i64.load32_u", "i64.load32_s",
		"i32.store", "i32.store8", "i32.store16", "i64.store", "i64.store8", "i64.store16", "i64.store32":
		b.store(in.D, in.X)
		b.stmt(b.hostCall(in.Op, in.Imm, in.D))
		if b.locals != nil {
			for i := in.D; i < in.D+in.Y; i++ {
				b.stmt(b.set(i, b.frameSlot(i)))
			}
		}
	case "select":
		b.choose(in.D, b.binary(ir.ONE, b.slot(uint32(in.Imm)), b.lit(0)), b.slot(in.X), b.slot(in.Y))
	case "i32.const", "i64.const":
		b.stmt(b.set(in.D, b.lit(in.Imm)))
	default:
		b.numeric(in, name)
	}
}

func wasmCast(t types.Kind, n ir.Node) ir.Node {
	return typecheck.Conv(n, types.Types[t])
}

// The signedness of operands depends on the instruction. Narrow i32 results
// before widening to a frame word so the high half is always zero.
func (b *wasmBuilder) numeric(in instruction, name string) {
	prefix, op, _ := strings.Cut(name, ".")
	width, unsigned, signed := 64, types.TUINT64, types.TINT64
	if prefix == "i32" {
		width, unsigned, signed = 32, types.TUINT32, types.TINT32
	} else if prefix != "i64" {
		panic(fmt.Sprintf("invalid plan opcode %#x", in.Op))
	}
	t := unsigned
	if strings.HasSuffix(op, "_s") {
		t = signed
	}
	x := func() ir.Node { return wasmCast(t, b.slot(in.X)) }
	y := func() ir.Node { return wasmCast(t, b.slot(in.Y)) }
	var v ir.Node
	switch op {
	case "eqz":
		b.choose(in.D, b.binary(ir.OEQ, b.slot(in.X), b.lit(0)), b.lit(1), b.lit(0))
		return
	case "eq", "ne", "lt_s", "lt_u", "le_s", "le_u", "gt_s", "gt_u", "ge_s", "ge_u":
		cmp := map[string]ir.Op{"eq": ir.OEQ, "ne": ir.ONE, "lt": ir.OLT, "le": ir.OLE, "gt": ir.OGT, "ge": ir.OGE}
		b.choose(in.D, b.binary(cmp[op[:2]], x(), y()), b.lit(1), b.lit(0))
		return
	case "clz", "ctz", "popcnt", "rotl", "rotr":
		helper := b.helpers[fmt.Sprintf("%s%d", op, width)]
		args := []ir.Node{b.slot(in.X)}
		if op == "rotl" || op == "rotr" {
			args = append(args, b.slot(in.Y))
		}
		v = typecheck.Call(b.pos, helper.Nname, args, false)
	case "wrap_i64", "extend_i32_u":
		v = wasmCast(types.TUINT32, b.slot(in.X))
	case "extend8_s":
		v = wasmCast(types.TINT8, b.slot(in.X))
	case "extend16_s":
		v = wasmCast(types.TINT16, b.slot(in.X))
	case "extend32_s", "extend_i32_s":
		v = wasmCast(types.TINT32, b.slot(in.X))
	case "shl", "shr_u", "shr_s":
		shift := ir.ORSH
		if op == "shl" {
			shift = ir.OLSH
		}
		count := b.binary(ir.OAND, b.slot(in.Y), b.lit(uint64(width-1)))
		v = b.binary(shift, x(), count)
	case "div_s", "div_u", "rem_s", "rem_u":
		b.trapIf(b.binary(ir.OEQ, b.slot(in.Y), b.lit(0)), opDivideByZero)
		if op == "div_s" {
			// Go defines MinInt / -1 to wrap. Wasm traps on division,
			// but agrees with Go on a zero remainder for this pair.
			min := uint64(1) << (width - 1)
			isMin := b.binary(ir.OEQ, b.slot(in.X), b.lit(min))
			isMinusOne := b.binary(ir.OEQ, b.slot(in.Y), b.lit(min*2-1))
			b.trapIf(ir.NewLogicalExpr(b.pos, ir.OANDAND, isMin, isMinusOne), opIntegerOverflow)
		}
		kind := ir.ODIV
		if strings.HasPrefix(op, "rem") {
			kind = ir.OMOD
		}
		v = b.binary(kind, x(), y())
	case "add", "sub", "mul", "and", "or", "xor":
		kind := map[string]ir.Op{"add": ir.OADD, "sub": ir.OSUB, "mul": ir.OMUL, "and": ir.OAND, "or": ir.OOR, "xor": ir.OXOR}
		v = b.binary(kind[op], x(), y())
	default:
		panic("unsupported numeric plan operation " + name)
	}
	b.stmt(b.set(in.D, wasmCast(types.TUINT64, wasmCast(unsigned, v))))
}
