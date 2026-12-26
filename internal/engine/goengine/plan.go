//go:build wazero_goengine && linux && amd64 && cgo

package goengine

// A functionPlan is consumed at compile time. Slots include all parameters,
// zero-initialized locals and the maximum operand space. Results are contiguous.
type functionPlan struct {
	Params, Results   uint32
	Slots, ResultBase uint32
	Code              []instruction
}

// Op is a Wasm opcode for numeric operations, select, globals, memory, call
// or unreachable. Other control and local operations lower to the private
// opcodes below. For binary operations D = X op Y, for unary D = op X,
// and for constants D = Imm. Select sets D to X if slot Imm is nonzero,
// or Y otherwise. For calls, globals and memory, X and Y count inputs and
// outputs at D shared with the callback. An i32 occupies the low 32 bits
// with high bits cleared.
type instruction struct {
	Op      byte
	D, X, Y uint32
	Imm     uint64
}

// These bytes are private to the plan and are never accepted from the guest.
const (
	opMove            byte = 0xe0 + iota // D = X
	opLabel                              // define label D
	opJump                               // goto D
	opJumpZero                           // goto D if X == 0
	opJumpNonzero                        // goto D if X != 0
	opJumpEqual                          // goto D if X == Imm (br_table)
	opPoll                               // check for termination at a loop header
	opDivideByZero                       // trap emitted by native code
	opIntegerOverflow                    // trap emitted by native code
)

// nativeFunc has a built-in-types-only ABI shared with the plugin. Its
// callback takes (opcode, immediate, slot). For calls the immediate is the
// function index and slot starts the in/out area. For globals it is the
// global index. For loads/stores it is the offset and the slot holds the
// address, followed by the value for stores. Results overwrite the slot.
// Poll and trap callbacks have no operands.
type nativeFunc = func([]uint64, func(uint32, uint64, uint32))

// compilerInput is the data-only protocol to the private compiler process.
// Names come from wazero's opcode table, never from the guest's name section.
type compilerInput struct {
	Names     [256]string
	Functions []functionPlan
}
