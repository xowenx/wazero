//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/internal/internalapi"
	"github.com/tetratelabs/wazero/internal/wasm"
	"github.com/tetratelabs/wazero/internal/wasmdebug"
	"github.com/tetratelabs/wazero/internal/wasmruntime"
)

// An export can refer to an imported function. Keep both the exporting
// instance and the target so a re-exported host receives its caller.
type exportedFunction struct {
	internalapi.WazeroOnlyType
	module *moduleEngine
	target *function
	spare  atomic.Pointer[call]
}

func (f *function) definition() api.FunctionDefinition {
	return f.owner.instance.Source.FunctionDefinition(f.index)
}

func (f *exportedFunction) Definition() api.FunctionDefinition {
	return f.target.definition()
}

func (f *exportedFunction) Call(ctx context.Context, params ...uint64) ([]uint64, error) {
	typ := f.target.typ
	if n := typ.ParamNumInUint64; len(params) != n {
		return nil, fmt.Errorf("expected %d params, but passed %d", n, len(params))
	}
	var results []uint64
	if n := typ.ResultNumInUint64; n > 0 {
		results = make([]uint64, n)
	}
	if err := f.call(ctx, params, results); err != nil {
		return nil, err
	}
	return results, nil
}

func (f *exportedFunction) CallWithStack(ctx context.Context, stack []uint64) error {
	params, results, err := wasm.SplitCallStack(f.target.typ, stack)
	if err != nil {
		return err
	}
	return f.call(ctx, params, results)
}

// Keep the Wasm frames separate from the Go stack for trap diagnostics.
type call struct {
	ctx      context.Context
	root     *wasm.ModuleInstance
	frames   []callFrame
	words    int // total capacity of retained frame slots
	dispatch func(uint32, uint64, uint32)
}

type callFrame struct {
	target *function
	slots  []uint64
}

func (f *exportedFunction) call(ctx context.Context, params, results []uint64) (err error) {
	m := f.module.instance
	if f.module.ensureTermination && ctx.Err() != nil {
		m.CloseWithCtxErr(ctx)
	}
	if err = m.FailIfClosed(); err != nil {
		return err
	}

	// An active invocation owns its scratch exclusively, even if a host
	// function re-enters this export before the current call returns.
	c := f.spare.Swap(nil)
	if c == nil {
		c = &call{}
		c.dispatch = c.callback
	}
	c.ctx, c.root = ctx, m
	defer func() {
		if v := recover(); v != nil {
			builder := wasmdebug.NewErrorBuilder()
			for i := len(c.frames) - 1; i >= 0 && len(c.frames)-i <= wasmdebug.MaxFrames; i-- {
				def := c.frames[i].target.definition()
				builder.AddFrame(def.DebugName(), def.ParamTypes(), def.ResultTypes(), nil)
			}
			err = builder.FromRecovered(v)
		} else {
			err = m.FailIfClosed()
		}

		// Retain at most 32 KiB of slot storage and 64 frame descriptors
		// per exported handle. A panic skips the normal frame pops.
		if c.words <= 4096 && cap(c.frames) <= 64 {
			c.ctx, c.root = nil, nil
			for i := range c.frames {
				c.frames[i].target = nil
			}
			c.frames = c.frames[:0]
			f.spare.Store(c)
		}
	}()
	if f.module.ensureTermination && ctx.Done() != nil {
		defer m.CloseModuleOnCanceledOrTimeout(ctx)()
	}
	c.invoke(f.target, m, params, results)
	return nil
}

// Match the interpreter's recursion ceiling before exhausting the Go stack.
const callStackCeiling = 2000

func (c *call) push(f *function, size int) []uint64 {
	depth := len(c.frames)
	if depth == callStackCeiling {
		panic(wasmruntime.ErrRuntimeStackOverflow)
	}
	if depth < cap(c.frames) {
		c.frames = c.frames[:depth+1]
	} else {
		c.frames = append(c.frames, callFrame{})
	}
	frame := &c.frames[depth]
	frame.target = f
	if size > cap(frame.slots) {
		c.words += size - cap(frame.slots)
		frame.slots = make([]uint64, size)
	} else {
		frame.slots = frame.slots[:size]
		clear(frame.slots) // locals must be zero on every invocation
	}
	// A host may see only its own argument and result area.
	return frame.slots[:size:size]
}

func (c *call) invoke(f *function, caller *wasm.ModuleInstance, params, results []uint64) {
	m := f.owner.instance
	if err := m.FailIfClosed(); err != nil {
		panic(err)
	}
	size := int(f.slots)
	if f.host != nil {
		size = max(len(params), len(results))
	}
	slots := c.push(f, size)
	copy(slots, params)
	narrowI32(slots, f.typ.Params)
	if f.host != nil {
		switch h := f.host.(type) {
		case api.GoFunction:
			h.Call(c.ctx, slots)
		case api.GoModuleFunction:
			h.Call(c.ctx, caller, slots)
		default:
			panic("goengine: unknown host function type")
		}
		copy(results, slots)
		narrowI32(results, f.typ.Results)
		if err := caller.FailIfClosed(); err != nil {
			panic(err)
		}
	} else {
		f.native(slots, c.dispatch)
		copy(results, slots[f.resultBase:])
	}
	last := len(c.frames) - 1
	c.frames[last].target = nil
	c.frames = c.frames[:last]
}

func narrowI32(slots []uint64, types []wasm.ValueType) {
	for i, t := range types {
		if t == wasm.ValueTypeI32 {
			slots[i] = uint64(uint32(slots[i]))
		}
	}
}

// callback is the boundary between native code and instance-specific state.
// The native call site supplies constant op, immediate and slot numbers.
func (c *call) callback(op uint32, imm uint64, d uint32) {
	current := &c.frames[len(c.frames)-1]
	owner, frame := current.target.owner, current.slots
	m := owner.instance
	switch byte(op) {
	case wasm.OpcodeCall:
		f := &owner.functions[imm]
		stack := frame[d:]
		c.invoke(f, m, stack[:f.typ.ParamNumInUint64], stack[:f.typ.ResultNumInUint64])
	case wasm.OpcodeGlobalGet:
		g := m.Globals[imm]
		v, _ := g.Value()
		if g.Type.ValType == wasm.ValueTypeI32 {
			v = uint64(uint32(v))
		}
		frame[d] = v
	case wasm.OpcodeGlobalSet:
		m.Globals[imm].SetValue(frame[d], 0)
	case opPoll:
		// An imported guest can be looping while its caller is canceled.
		if err := c.root.FailIfClosed(); err != nil {
			panic(err)
		}
		if m != c.root {
			if err := m.FailIfClosed(); err != nil {
				panic(err)
			}
		}
	case wasm.OpcodeUnreachable:
		panic(wasmruntime.ErrRuntimeUnreachable)
	case opDivideByZero:
		panic(wasmruntime.ErrRuntimeIntegerDivideByZero)
	case opIntegerOverflow:
		panic(wasmruntime.ErrRuntimeIntegerOverflow)
	default:
		memoryAccess(m.MemoryInstance, byte(op), imm, frame[d:])
	}
}
