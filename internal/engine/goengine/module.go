//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/internal/wasm"
	"github.com/tetratelabs/wazero/internal/wasmruntime"
)

type moduleEngine struct {
	instance          *wasm.ModuleInstance
	functions         []function
	ensureTermination bool
}

type function struct {
	compiledFunction
	owner *moduleEngine // defining instance, preserved across imports
	index wasm.Index
	typ   *wasm.FunctionType
	host  any
}

func (m *moduleEngine) ResolveImportedFunction(index, _ wasm.Index, importedIndex wasm.Index, imported wasm.ModuleEngine) {
	m.functions[index] = imported.(*moduleEngine).functions[importedIndex]
}

func (m *moduleEngine) NewFunction(index wasm.Index) api.Function {
	return &exportedFunction{module: m, target: &m.functions[index]}
}

// Use the store's globals and current memory directly. No addresses into
// mutable linear memory are retained in native code across a grow.
func (*moduleEngine) DoneInstantiation()                      {}
func (*moduleEngine) ResolveImportedMemory(wasm.ModuleEngine) {}
func (*moduleEngine) MemoryGrown()                            {}
func (*moduleEngine) OwnsGlobals() bool                       { return false }
func (*moduleEngine) GetGlobalValue(wasm.Index) (uint64, uint64) {
	panic("goengine: globals are owned by the store")
}

func (*moduleEngine) SetGlobalValue(wasm.Index, uint64, uint64) {
	panic("goengine: globals are owned by the store")
}

// Tables and function references are rejected during lowering.
func (*moduleEngine) LookupFunction(*wasm.TableInstance, wasm.FunctionTypeID, wasm.Index) (*wasm.ModuleInstance, wasm.Index) {
	panic(wasmruntime.ErrRuntimeInvalidTableAccess)
}

func (*moduleEngine) FunctionInstanceReference(wasm.Index) wasm.Reference {
	panic("goengine: function references are unsupported")
}
