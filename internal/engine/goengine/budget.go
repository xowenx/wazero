//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"fmt"

	"github.com/tetratelabs/wazero/internal/wasm"
)

// These are GoEngine admission limits after shared decoding and validation.
// Count defined functions and their encoded instructions, excluding imports
// and the separately decoded local types. Frame slots include all locals.
const (
	maxModuleFunctions      = 4096
	maxImportTypes          = (8 << 20) / 4 // One uint32 type index per imported function.
	maxModuleBodyBytes      = 1 << 20
	maxModuleInstructions   = 65536
	maxFunctionInstructions = 16384
	maxFunctionSlots        = 16384
	maxCompilerInputBytes   = 8 << 20
)

func checkModuleBudget(m *wasm.Module) error {
	code := m.CodeSection
	if m.ImportFunctionCount > maxImportTypes {
		return fmt.Errorf("goengine: imported function type indices exceed limit %d", maxImportTypes)
	}
	if len(code) > maxModuleFunctions {
		return fmt.Errorf("goengine: defined functions exceed limit %d", maxModuleFunctions)
	}
	left := maxModuleBodyBytes
	for i := range code {
		if len(code[i].Body) > left {
			return fmt.Errorf("goengine: cumulative function body bytes exceed limit %d", maxModuleBodyBytes)
		}
		left -= len(code[i].Body)
	}
	return nil
}

// Check independent callers of compileNative as well, including batches of
// functions originating in different modules. No JSON allocation is needed.
func checkPlanBudget(plans []functionPlan) error {
	if len(plans) > maxModuleFunctions {
		return fmt.Errorf("goengine: defined functions exceed limit %d", maxModuleFunctions)
	}
	var total int
	for i := range plans {
		p := &plans[i]
		if p.Slots > maxFunctionSlots || p.Params > maxFunctionSlots || uint64(p.ResultBase)+uint64(p.Results) > maxFunctionSlots {
			return fmt.Errorf("goengine: function[%d] frame slots exceed limit %d", i, maxFunctionSlots)
		}
		if len(p.Code) > maxFunctionInstructions {
			return fmt.Errorf("goengine: function[%d] instructions exceed limit %d", i, maxFunctionInstructions)
		}
		if len(p.Code) > maxModuleInstructions-total {
			return fmt.Errorf("goengine: module instructions exceed limit %d", maxModuleInstructions)
		}
		total += len(p.Code)
	}
	return checkCompilerInputBudget(len(plans), total)
}

// Bound encoding/json's compact output at the maximum width of each unsigned
// field, including a trailing comma. An empty Code may encode as null or [].
// The fixed name table comes from wazero. Escaping takes at most six bytes
// per input byte. Tests check these bounds against the actual wire format.
const (
	jsonFunctionBytes    = len(`{"Params":4294967295,"Results":4294967295,"Slots":4294967295,"ResultBase":4294967295,"Code":null},`)
	jsonInstructionBytes = len(`{"Op":255,"D":4294967295,"X":4294967295,"Y":4294967295,"Imm":18446744073709551615},`)
)

var jsonHeaderBytes = func() int {
	n := len(`{"Names":[],"Functions":null}`)
	for _, name := range newCompilerInput(nil).Names {
		n += len(`"",`) + 6*len(name)
	}
	return n
}()

func checkCompilerInputBudget(functions, instructions int) error {
	left := maxCompilerInputBytes - jsonHeaderBytes
	if functions > left/jsonFunctionBytes || instructions > (left-functions*jsonFunctionBytes)/jsonInstructionBytes {
		return fmt.Errorf("goengine: compiler input bytes exceed limit %d", maxCompilerInputBytes)
	}
	return nil
}
