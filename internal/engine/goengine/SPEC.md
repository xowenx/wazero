# GoEngine v0.1

This is a fork-only research milestone based on wazero/wazero@403749ff.
Its question is whether an existing wazero application can run a new, validated
integer Wasm module as Go-native code through the existing Engine contract.
A successful result is a functioning third engine with reproducible evidence.
No performance improvement or upstream adoption is assumed.

## User contract

Build with `-tags=wazero_goengine` on Linux/amd64 with CGO, GCC and Go 1.27.5
including its sources. Choose `wazero.NewRuntimeConfigGoCompiler()` explicitly.
The normal compiler, interpreter and automatic selection retain their behavior.
Use the normal CompileModule, InstantiateModule, ExportedFunction, Call and
CallWithStack APIs. Keep the existing Go module path and Engine interfaces.
A shared CompilationCache must distinguish all three engines.

This milestone is for trusted local inputs and build environments only.
The compiler adapter depends on private Go APIs. A Go plugin executes with
the privileges of the host and cannot be unloaded. Restrict the number and
size of distinct modules. An application that needs sandboxing, cross-compilation
or a toolchain-free deployment should use the existing engines.

## Compilation and execution

1. Reuse wazero's binary decoding, validation, module IDs, linking and store.
   A Go host module takes the normal Go host function path.
2. For guest functions, lower validated bytecode to explicit slots and labels
   at CompileModule time. Accept new byte sequences, signatures and control flow
   within the subset. Do not match fixtures or dispatch an instruction stream
   at invocation time.
3. Construct typed `cmd/compile/internal/ir` bodies in an isolated compiler
   process using a temporary Go source overlay. Feed data and generated numeric
   identifiers across the boundary. Never inject guest names or text as Go code.
   Reuse Go's optimization, SSA, stack map and machine code generation. Leave
   GOROOT and the user's module files unchanged. Isolation contains the
   compiler's global state and fatal exits for previously unseen inputs.
4. Link a Go plugin, load it with plugin.Open and bind one native function per
   defined guest function. Only immutable code can be reused. Parameters,
   locals, operand slots, instance memory, globals, context and call depth are
   specific to the call or instance. Preserve active instances across compiled
   handle deletion. Release engine cache entries on close. Plugin text remains
   mapped for the process lifetime. No persistent executable cache in v0.1.
5. Generate integer expressions and branches in Go IR. A narrow Go callback
   may resolve direct calls, globals, memory accesses, termination checks and
   traps. No execution through the interpreter or wazevo, including on errors.

## Required subset

- i32 and i64 parameters, results, locals and globals, including mutable globals
  and multiple results. Wrap to the Wasm width and preserve signed and unsigned
  interpretations. Constants, comparisons, eqz, arithmetic, division, remainder,
  bit operations, masked shifts, rotates, counts, wrap and integer extensions.
- Nop, unreachable, drop, select, local.get/set/tee, global.get/set, block,
  loop, if/else, br, br_if, br_table, return, direct calls and recursion.
  Preserve block arguments and branch values, including overlapping moves.
- One wasm32 unshared linear memory, active data, integer loads and stores of
  every width, sign extension, unaligned accesses, size and grow. Compute
  effective addresses without wrapping. Failed growth returns i32(-1).
- Direct Go host calls via both GoFunction and GoModuleFunction. Forward the
  calling module and context. Support guest imports and distinct instances.
- Surface wazero traps for unreachable, divide by zero, signed division overflow,
  bounds errors and excessive recursion. Preserve successful calls after a trap.
  WithCloseOnContextDone must interrupt a running guest loop.

Reject unsupported guest features at compile time with a GoEngine diagnostic
before native compilation, including unsupported instructions in dead code.
This covers floats, tables and indirect calls, references, SIMD, threads,
exceptions, bulk-memory instructions and WasmGC where accepted by the decoder.
The normal decoder or validator can reject invalid modules earlier. Reject
non-nil function listeners explicitly until implemented. Report compiler,
linker, loader and incompatible toolchain failures to the caller.

## Internal contract

All GoEngine files are opt-in. The engine calls
`lowerModule(m *wasm.Module, ensureTermination bool) ([]functionPlan, error)`
for guests after validation, then
`compileNative(ctx context.Context, plans []functionPlan) ([]nativeFunc, error)`.
Both slices use CodeSection order, excluding imports. A function's frame is
zeroed and contains parameters, other locals, then operands. Slot indices
are absolute within the frame. On return the caller reads the declared number
of values starting at ResultBase. An empty body list requires no plugin.
The exact private record and callback layout is in [plan.go](plan.go).
This interface is internal and may change as the experiment evolves.

## Acceptance checks

- Run the same Wasm bytes and inputs through the interpreter, wazevo and
  GoEngine via the public API. Compare integer results, observable memory,
  globals, host effects and trap categories. Include boundary values, a
  nested loop, a branch carrying values, recursion and more than one module.
- Exercise cancellation of a live loop, per-instance state isolation, cache
  reuse and deletion, concurrent independent calls, unsupported input rejection,
  and build failure reporting. Check a generated native function independently
  from the engine wrapper. Run baseline tests without the tag.
- Document the exact commands, prerequisites, limitations and measured costs
  of compilation and warm calls. Keep results separate from performance claims.
  Record any failing checks or scope changes.

Future work includes eliminating external link/load overhead, evaluating
in-process compiler isolation, broader spec coverage and a separate WasmGC
object representation experiment. No upstream PR, default engine change,
production sandbox, in-memory linker or WasmGC implementation in this milestone.
