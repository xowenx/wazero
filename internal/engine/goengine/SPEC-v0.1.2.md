# GoEngine v0.1.2 · Compiler reuse and execution experiments

Use the accepted [v0.1.1](SPEC-v0.1.1.md) commit as the baseline. Retain its
limits, support matrix and failure semantics. The public API remains opt-in.

## Required default behavior

Within a process reuse the immutable private compiler executable. For two
different validated guest plans A and B followed by B again, require exactly
one successful private compiler build, two independent guest compilations and
links, and no external tools on the final plugin hit. Verify guest results in
fresh runtimes as well as cached handles. Include concurrent cache misses.
The default tagged GoEngine must satisfy this check without an experiment flag.

Keep a bounded, process-local byte cache. Include the real toolchain, sources
and overlay, version, target and build flags in its identity. A new plugin still
checks the toolchain. A loaded plugin remains usable without it. Use private
temporary workspaces with exclusive executable creation and cleanup. Keep the
per-guest compiler process and plugin loader. Exercise cancellation, failed
build retry, key changes, race and trimpath. Never persist executable artifacts
in the wazero compilation cache.

## Independent experiments

- Generate direct calls only for known local guest functions. Preserve import
  and host dispatch, distinct frames, the 2,000-frame ceiling, trap backtraces,
  close and cancellation checks, and re-entry. Include import boundaries,
  relevant type information, ABI and optimization choices in the code identity.
- Test integer load/store with full-width effective address checks before any
  write. Observe the current memory after growth or a callback. Preserve signed
  loads, unaligned accesses, failed growth and aliasing.
- Test access to store-owned local integer globals with instance isolation,
  mutability and i32 truncation. Keep imported and delegated globals coherent.
- Measure redundant frame clearing. All locals start at zero, including wide
  frames, reused frames, host-visible slots and calls following a trap.
- Diagnose the private-table candidate separately. Check imports, exports,
  initializers, elements and instructions, including dead code. Preserve host
  observation through experimental/table and default rejection.

## Measurement and promotion

Use identical bytes, target, toolchain and hardware. Record at least eight
paired trials with alternating order, fresh processes, warm Go build cache and
separate first build, different module, resident hit, first result and hot call
measurements. Preserve raw samples and medians. Check that the different-module
improvement reproduces. Measure allocation and peak memory separately from
instrumentation. Include real MoonBit programs at original scale, distinguish
loop controls and WASI proxies, and preserve all reference engines and negative
cases. Never infer causality from a single hosted-runner timing.

Measure each experiment independently before combining winners. Promote only
repeatable improvements that pass semantic, coverage and resource checks.
Document negative results. Keep WasmGC, in-process linking, plugin unloading
and any change of default wazero engine outside these milestones.
