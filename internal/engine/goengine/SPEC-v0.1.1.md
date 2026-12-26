# GoEngine v0.1.1 · Bounded compilation and coverage

Base [v0.1](SPEC.md), fork revision 39382287. The opt-in API, platform, integer
subset, isolated compiler and trust boundary stay in effect. Keep the existing
compiler and interpreter unchanged. All checks below must be reproducible
before using this revision as the performance baseline for [v0.1.2](SPEC-v0.1.2.md).

## Admission after shared validation

| Resource | Initial internal limit |
| --- | ---: |
| Defined guest functions per module | 4,096 |
| Imported function type index storage | 8 MiB (2,097,152 uint32 indices) |
| Cumulative function body bytes | 1 MiB |
| Emitted instructions per module | 65,536 |
| Emitted instructions and frame slots per function | 16,384 each |
| Serialized compiler input | 8 MiB |
| Concurrent compilations and queued jobs per process | 2 running, 32 waiting |
| Single linked plugin file | 8 MiB |
| Process lifetime plugin count and cumulative file sizes | 256, 512 MiB |

- Reject oversize input before allocating the corresponding plan, growing
  instruction slices or marshaling JSON. Check arithmetic before narrowing.
  Account for branch-table expansion and multi-value moves. Preserve explicit
  unsupported-feature diagnostics, including unreachable instructions.
- Merge overlapping requests for an identical module before lowering. Share
  immutable code for identical compiler inputs across runtimes. Include every
  code generation choice in the identity. Cache hits, host functions and empty
  bodies consume no new plugin quota. Keep handle ownership separate.
- Bound work from lowering through loading. Honor cancellation while queued,
  waiting on another build and running tools. A canceled caller must not poison
  other callers. Test saturation, concurrency peaks, retry, closing an engine
  mid-build, child cleanup and the absence of leaked reservations.
- Reserve plugin capacity before starting tools. Measure the actual file before
  load. A new reservation requires the whole 8 MiB free even if the next
  plugin would be smaller. Refund on failure before Open. Once Open starts, account conservatively
  even on a load or bind error. Closing an engine or handle cannot unload code.
- Report the exhausted resource and limit. These are admission limits inside
  GoEngine. Shared decoding and validation run earlier. Neither compiler RSS
  nor the memory of an untrusted application is bounded by this contract.

## Evidence required

1. Retain the deduplicated lowering corpus. Exercise increasing numbers of
   repeated bodies, equal-length distinct bodies and real MoonBit code without
   deduplication. Record function and instruction counts, phase times, file
   sizes and peak memory with the measurement scope. Confirm early rejection
   without starting tools. Keep the original huge and hammer tests tracked
   separately for isolated v0.5 stress runs.
2. Reuse the upstream assertions for fuzz cases 708, 725, 733, 1812, 2017 and
   2070. Preserve the logging oracle for 2078 and record the listener blocker.
   Reproduce the MoonBit SIMD validation difference using standard and relaxed
   SIMD controls. Do not enable a new proposal.
3. Carry every suite in [the matrix](COVERAGE.md) forward. Account separately
   for stateful scripts, module probes, engine cases, fuzz binaries, external
   inputs, MoonBit core drivers and program runs. Distinguish parents and child
   tests, original and smoke inputs, target, engine, configuration, input digest,
   last phase, diagnostic, remaining dependencies and review milestone.
   A successful probe or checked blocker never counts as guest execution.
4. Check for missing and duplicate rows, unexpected skips, changed blockers and
   wrong bytes. Keep raw artifacts. Identify the actual tested revision in both
   fast and full CI. Retain default, tagged, no-CGO, race, vet, pinned toolchain,
   all existing benchmarks and five-process measurements. Add an actual guest
   computation beside the original WASI proxies. Keep disabled cases visible.
