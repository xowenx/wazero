# Run the GoEngine experiment

[Specification](../../internal/engine/goengine/SPEC.md) · [设计和验收记录](../../internal/engine/goengine/README.md) · [MoonBit source](testdata/limits.mbt) · [Raw measurements](measurements.csv)

This example runs a MoonBit account limit check through the experimental
GoEngine in this fork. The Go host compiles one Wasm binary and creates two
instances. Each starts with its own zero balance. Reserving 70 of 100
succeeds, reserving 31 more fails, and reserving 30 reaches the limit.

Use a trusted Linux/amd64 development environment with **Go 1.27.5** including
the compiler sources, CGO enabled, GCC, and an executable temporary directory.
Use the same Go installation on PATH for building and running the example.
MoonBit is only needed to [rebuild the guest](testdata/README.md). The first
build can take longer while Go populates its build cache.

```sh
git clone --single-branch --branch goengine-v0.1 https://github.com/xowenx/wazero.git
cd wazero
export GOTOOLCHAIN=local CGO_ENABLED=1
go version
go run -tags=wazero_goengine ./examples/goengine
```

```text
alice requested 70, used 70 of 100
alice requested 31, over limit
alice requested 30, used 100 of 100
bob requested 70, used 70 of 100
bob requested 31, over limit
bob requested 30, used 100 of 100
```

In [main.go](main.go) the only engine-specific application code is the runtime
configuration. Compilation, instantiation and calls use wazero's public API.

```go
r := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigGoCompiler())
defer r.Close(ctx)
```

The Go module path remains `github.com/tetratelabs/wazero`. A separate local
application can point its dependency at this checkout with
`go mod edit -replace=github.com/tetratelabs/wazero=../wazero` if that is its
relative path. Build the application with the same tag.

**Use only with trusted inputs.** The compiler and linker run as external
tools. Native plugins execute with the privileges of the host and remain
mapped until the process exits. The ordinary MoonBit release binary uses
`memory.fill`, which v0.1 rejects. This example embeds the checked-in
Binaryen-lowered variant. Both files use linear memory.

## Measurements on the same module

Run `sh examples/goengine/measure.sh` from the repository root. The script
builds a test executable once and runs five fresh processes. Each first
compiles the same 2,104-byte module with each engine and records the time to
the first `used(2)` result. The interval starts immediately before
`CompileModule`, includes instantiation and the guest start function, and
excludes runtime construction. Go's build cache was warm. The GoEngine
interval includes building the private compiler, compiling the guest,
linking and opening its plugin.

The [benchmark](../../goengine_moonbit_test.go) then reuses a function and
two-word argument stack for `work(n, 123)` via `CallWithStack`. It checks the
result against a Go implementation before and after each timed loop. Each
invocation performs either one or 4,096 multiply-add steps.

| Engine | Compile | Through first result | Warm, 1 step | Warm, 4,096 steps | Allocations per warm call |
| --- | ---: | ---: | ---: | ---: | ---: |
| Interpreter | 2.79 ms | 4.52 ms | 346.50 ns | 408.38 µs | 1 |
| wazevo | 5.00 ms | 5.41 ms | 26.46 ns | 5.80 µs | 0 |
| GoEngine | 1,190.75 ms | 1,190.82 ms | 45.35 ns | 5.61 µs | 0 |

These are medians of [five runs](measurements.csv) on Linux/amd64, AMD EPYC
9V74, four CPUs of quota, GOMAXPROCS=4, Go 1.27.5 and GCC 14.2.0. The
workload and engine sources were at `e0b83d40`. Each process measured
interpreter, wazevo and GoEngine in that order. Warm benchmarks used 500 ms
per case. Long-loop ranges overlap at 5.00–6.09 µs for wazevo and 5.30–7.05 µs
for GoEngine. This input shows similar long-loop times and a substantial
compilation penalty. It does not establish a general speed advantage.

## Compiler and plugin lifecycle

From the root, run `python3 examples/goengine/measure_builds.py RESULTS --scale`.
This builds a test binary once and excludes a warmup process. Each of the
eight fresh processes compiles and executes factorial, a different MoonBit
module and the same MoonBit bytes again, closing and recreating the runtime
between inputs. The tests verify the number of actual commands, loader calls
and the guest results. Each CSV row records the tested revision and input hash.

For a paired comparison add `--baseline PATH_TO_V0_1_1_CHECKOUT`. Use clean
worktrees. Runs alternate order, with the same Go tools and shared warm build
cache. First result includes compilation. Missing stage times mean the tool
was never started. Host and largest child peak RSS are cumulative per process
on Linux, measured in KiB. Do not add the two peaks. The optional 12 scale
cases exercise compilation and rejection in separate processes. They do not
measure execution of the enlarged modules.
