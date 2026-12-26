//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import "github.com/tetratelabs/wazero/internal/wasm"

// Each block consumes parameters and leaves results starting at base.
// A branch to a loop targets its header and passes parameters. All other
// branches go to a continuation and pass results. Label zero means unused.
type controlFrame struct {
	base, params, results  uint32
	header, otherwise, end uint32
}

func (l *lowerer) label() uint32 {
	l.lastLabel++
	return l.lastLabel
}

func (l *lowerer) openBlock(op wasm.Opcode, t *wasm.FunctionType) {
	var f controlFrame
	if l.live {
		switch op {
		case wasm.OpcodeIf:
			f.otherwise = l.label()
			l.emit(instruction{Op: opJumpZero, D: f.otherwise, X: l.stack(1, 0)})
		case wasm.OpcodeLoop:
			f.header = l.label()
			l.emit(instruction{Op: opLabel, D: f.header})
			if l.poll {
				l.emit(instruction{Op: opPoll})
			}
		}
		if l.budgetErr != nil {
			return
		}
		f.params = uint32(len(t.Params))
		f.results = uint32(len(t.Results))
		f.base = l.sp - f.params
	}
	l.frames = append(l.frames, f)
}

func (l *lowerer) continuation(f *controlFrame) uint32 {
	if f.end == 0 {
		f.end = l.label()
	}
	return f.end
}

func (l *lowerer) elseBlock() {
	f := &l.frames[len(l.frames)-1]
	if f.otherwise == 0 {
		return // The entire if is unreachable.
	}
	if l.live {
		l.emit(instruction{Op: opJump, D: l.continuation(f)})
		if l.budgetErr != nil {
			return
		}
	}
	l.live, l.sp = true, f.base+f.params
	l.emit(instruction{Op: opLabel, D: f.otherwise})
	f.otherwise = 0
}

func (l *lowerer) closeBlock() {
	last := len(l.frames) - 1
	f := l.frames[last]
	l.frames = l.frames[:last]
	// An omitted else preserves the block parameters as its results.
	for _, label := range []uint32{f.otherwise, f.end} {
		if label != 0 {
			l.live = true
			l.emit(instruction{Op: opLabel, D: label})
			if l.budgetErr != nil {
				return
			}
		}
	}
	if l.live {
		l.sp = f.base
		l.stack(0, f.results)
	}
}

func (l *lowerer) branch(depth uint32, conditional bool) {
	if !l.live {
		return
	}
	f := &l.frames[len(l.frames)-1-int(depth)]
	dest, arity := f.header, f.params
	if dest == 0 {
		dest, arity = l.continuation(f), f.results
	}

	var skip uint32
	if conditional {
		cond := l.stack(1, 0)
		if arity == 0 || l.sp-arity == f.base {
			l.emit(instruction{Op: opJumpNonzero, D: dest, X: cond})
			return
		}
		// On fallthrough br_if must keep its arguments in their old slots.
		skip = l.label()
		l.emit(instruction{Op: opJumpZero, D: skip, X: cond})
	}
	if src := l.sp - arity; src != f.base {
		// Discard excess operands. A slide is always downwards, so copying
		// forward is safe even if the source and destination overlap.
		if !l.live || !l.canEmit(arity) {
			return
		}
		for i := range arity {
			l.emit(instruction{Op: opMove, D: f.base + i, X: src + i})
		}
	}
	l.emit(instruction{Op: opJump, D: dest})
	if conditional {
		l.emit(instruction{Op: opLabel, D: skip})
	} else {
		l.live = false
	}
}

func (l *lowerer) branchTable() error {
	index := l.stack(1, 0)
	n := l.u32()
	if l.live && !l.canEmit(n) {
		return nil
	}
	// Use one landing pad per distinct depth so each path can relocate
	// arguments to its own destination without clobbering the others.
	labels := map[uint32]uint32{}
	var targets []uint32
	for i := range n {
		if i&1023 == 0 {
			if err := l.ctx.Err(); err != nil {
				return err
			}
		}
		depth := l.u32()
		if !l.live {
			continue
		}
		if labels[depth] == 0 {
			labels[depth] = l.label()
			targets = append(targets, depth)
		}
		l.emit(instruction{Op: opJumpEqual, D: labels[depth], X: index, Imm: uint64(i)})
	}
	l.branch(l.u32(), false) // Default.
	for _, depth := range targets {
		if l.budgetErr != nil {
			break
		}
		l.live = true
		l.emit(instruction{Op: opLabel, D: labels[depth]})
		l.branch(depth, false)
	}
	return nil
}
