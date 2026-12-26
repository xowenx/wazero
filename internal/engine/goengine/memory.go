//go:build wazero_goengine && linux && amd64 && cgo

package goengine

import (
	"encoding/binary"
	"math"

	"github.com/tetratelabs/wazero/internal/wasm"
	"github.com/tetratelabs/wazero/internal/wasmruntime"
)

func memoryAccess(mem *wasm.MemoryInstance, op byte, offset uint64, stack []uint64) {
	// Both operands are 32-bit, but their sum and the end of the access
	// can exceed 2^32. Check the full range before touching any bytes.
	window := func(width uint64) []byte {
		addr := uint64(uint32(stack[0])) + offset
		end := addr + width
		if end > uint64(len(mem.Buffer)) {
			panic(wasmruntime.ErrRuntimeOutOfBoundsMemoryAccess)
		}
		return mem.Buffer[addr:end]
	}
	switch op {
	case wasm.OpcodeMemorySize:
		stack[0] = uint64(mem.Pages())
	case wasm.OpcodeMemoryGrow:
		prev, ok := mem.Grow(uint32(stack[0]))
		if !ok {
			prev = math.MaxUint32
		}
		stack[0] = uint64(prev)
	case wasm.OpcodeI32Load, wasm.OpcodeI64Load32U:
		stack[0] = uint64(binary.LittleEndian.Uint32(window(4)))
	case wasm.OpcodeI64Load:
		stack[0] = binary.LittleEndian.Uint64(window(8))
	case wasm.OpcodeI32Load8U, wasm.OpcodeI64Load8U:
		stack[0] = uint64(window(1)[0])
	case wasm.OpcodeI32Load8S:
		stack[0] = uint64(uint32(int8(window(1)[0])))
	case wasm.OpcodeI64Load8S:
		stack[0] = uint64(int8(window(1)[0]))
	case wasm.OpcodeI32Load16U, wasm.OpcodeI64Load16U:
		stack[0] = uint64(binary.LittleEndian.Uint16(window(2)))
	case wasm.OpcodeI32Load16S:
		stack[0] = uint64(uint32(int16(binary.LittleEndian.Uint16(window(2)))))
	case wasm.OpcodeI64Load16S:
		stack[0] = uint64(int16(binary.LittleEndian.Uint16(window(2))))
	case wasm.OpcodeI64Load32S:
		stack[0] = uint64(int32(binary.LittleEndian.Uint32(window(4))))
	case wasm.OpcodeI32Store, wasm.OpcodeI64Store32:
		binary.LittleEndian.PutUint32(window(4), uint32(stack[1]))
	case wasm.OpcodeI64Store:
		binary.LittleEndian.PutUint64(window(8), stack[1])
	case wasm.OpcodeI32Store8, wasm.OpcodeI64Store8:
		window(1)[0] = byte(stack[1])
	case wasm.OpcodeI32Store16, wasm.OpcodeI64Store16:
		binary.LittleEndian.PutUint16(window(2), uint16(stack[1]))
	default:
		panic("goengine: unexpected native callback")
	}
}
