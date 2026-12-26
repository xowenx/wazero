//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"context"
	"errors"
	"sync"

	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/internal/filecache"
	"github.com/tetratelabs/wazero/internal/wasm"
)

// NewEngine returns a Go compiler engine. Validation precedes CompileModule.
// An executable plugin is never read from wazero's persistent cache.
func NewEngine(context.Context, api.CoreFeatures, filecache.Cache) wasm.Engine {
	return &engine{modules: make(map[wasm.ModuleID]*compiledModule), closed: make(chan struct{})}
}

type engine struct {
	mu      sync.Mutex
	modules map[wasm.ModuleID]*compiledModule
	closed  chan struct{}
}

type compiledModule struct {
	// Each public CompileModule call decodes a distinct module. Tracking
	// handles separately makes closing a handle twice harmless to its peers.
	refs              map[*wasm.Module]uint32
	functions         []compiledFunction
	ensureTermination bool
}

// A compiledFunction retains only the entry point and frame layout. The plan
// and all of its instructions can be collected after compilation.
type compiledFunction struct {
	native            nativeFunc
	slots, resultBase uint32
}

var errClosed = errors.New("goengine: engine closed")

func (e *engine) CompileModule(ctx context.Context, m *wasm.Module, listeners []experimental.FunctionListener, ensureTermination bool) error {
	for _, l := range listeners {
		if l != nil {
			return errors.New("goengine: function listeners are unsupported")
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	if e.modules == nil {
		e.mu.Unlock()
		return errClosed
	}
	if cached := e.modules[m.ID]; cached != nil {
		cached.refs[m]++
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()

	// Compilation may invoke the external toolchain. Allow unrelated modules
	// to be instantiated and released while it runs.
	var functions []compiledFunction
	if !m.IsHostModule {
		var err error
		functions, err = moduleBuilds.join(ctx, e.closed, m.ID, func(ctx context.Context) ([]compiledFunction, error) {
			plans, err := lowerModuleContext(ctx, m, ensureTermination)
			if err != nil || len(plans) == 0 {
				return nil, err
			}
			entries, err := compileAdmittedNative(ctx, plans)
			if err != nil {
				return nil, err
			}
			out := make([]compiledFunction, len(plans))
			for i, plan := range plans {
				out[i] = compiledFunction{native: entries[i], slots: plan.Slots, resultBase: plan.ResultBase}
			}
			return out, nil
		})
		if err != nil {
			return err
		}
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.modules == nil {
		return errClosed
	}
	if cached := e.modules[m.ID]; cached != nil {
		cached.refs[m]++
	} else {
		e.modules[m.ID] = &compiledModule{
			refs:              map[*wasm.Module]uint32{m: 1},
			functions:         functions,
			ensureTermination: ensureTermination,
		}
	}
	return nil
}

func (e *engine) CompiledModuleCount() uint32 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return uint32(len(e.modules))
}

func (e *engine) DeleteCompiledModule(m *wasm.Module) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if cached := e.modules[m.ID]; cached != nil {
		if cached.refs[m] > 1 {
			cached.refs[m]--
		} else {
			delete(cached.refs, m)
			if len(cached.refs) == 0 {
				delete(e.modules, m.ID)
			}
		}
	}
}

func (e *engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.modules != nil {
		close(e.closed)
		e.modules = nil
	}
	return nil
}

func (e *engine) NewModuleEngine(m *wasm.Module, instance *wasm.ModuleInstance) (wasm.ModuleEngine, error) {
	e.mu.Lock()
	cached := e.modules[m.ID]
	ok := cached != nil && cached.refs[m] > 0
	e.mu.Unlock()
	if !ok {
		return nil, errors.New("goengine: source module must be compiled before instantiation")
	}

	// Copy immutable entries into the instance. Closing a compiled module
	// can remove its cache entry even while these functions are running.
	me := &moduleEngine{
		instance:          instance,
		functions:         make([]function, int(m.ImportFunctionCount)+len(m.FunctionSection)),
		ensureTermination: cached.ensureTermination,
	}
	for i, typeIndex := range m.FunctionSection {
		idx := m.ImportFunctionCount + wasm.Index(i)
		fn := &me.functions[idx]
		fn.owner, fn.index, fn.typ = me, idx, &m.TypeSection[typeIndex]
		if m.IsHostModule {
			fn.host = m.CodeSection[i].GoFunc
		} else {
			fn.compiledFunction = cached.functions[i]
		}
	}
	return me, nil
}
