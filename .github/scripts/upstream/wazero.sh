#!/usr/bin/env bash
# Run every stock benchmark. Only the upstream external suites need different
# fixtures and iteration counts. Run from the wazero repository root.
set -euo pipefail
source "$(dirname "$0")/setup.sh"
suite=$1
report=$2
mkdir -p "$report"
go version >"$report/toolchain.log"
stdlib=internal/integration_test/stdlibs
sodium=internal/integration_test/libsodium
bench=.
duration=1x
packages=("./$stdlib")

case "$suite" in
  wazero)
    # Both excluded packages run below, on independent runners.
    go list ./... | grep -vE "/($stdlib|$sodium)$" >"$report/packages.txt"
    mapfile -t packages <"$report/packages.txt"
    duration=100ms
    ;;
  wasip1)
    # The host needs CGO for plugins. A wasip1/wasm guest needs Go's
    # non-cgo implementations (including os/user) during cross-compilation.
    CGO_ENABLED=0 make -C "$stdlib" build.gowasip1 SHELL='/bin/bash -e' 2>&1 | tee "$report/build.log"
    sha256sum "$stdlib"/testdata/go/*.test >"$report/modules.sha256"
    bench='^BenchmarkWasip1$'
    ;;
  zig)
    tools=$(mktemp -d)
    (
      cd "$tools"
      mkdir zig src binaryen
      fetch https://ziglang.org/download/0.11.0/zig-linux-x86_64-0.11.0.tar.xz zig.tar.xz \
        2d00e789fec4f71790a6e7bf83ff91d564943c5ee843c5fd966efc474b423047
      fetch https://ziglang.org/download/0.11.0/zig-0.11.0.tar.xz src.tar.xz \
        72014e700e50c0d3528cef3adf80b76b26ab27730133e8202716a187a799e951
      fetch https://github.com/WebAssembly/binaryen/releases/download/version_116/binaryen-version_116-x86_64-linux.tar.gz binaryen.tar.gz \
        c55b74f3109cdae97490faf089b0286d3bba926bb6ea5ed00c8c784fc53718fd
      tar -xJf zig.tar.xz --strip-components=1 -C zig
      tar -xJf src.tar.xz --strip-components=1 -C src
      tar -xzf binaryen.tar.gz --strip-components=1 -C binaryen
    )
    PATH="$tools/zig:$tools/binaryen/bin:$PATH" make -C "$stdlib" build.zig zigroot="$tools/src"
    sha256sum "$stdlib"/testdata/zig/*.wasm >"$report/modules.sha256"
    bench='^BenchmarkZig$'
    ;;
  libsodium)
    packages=("./$sodium")
    rev=7e86d68e99e60130899fbe3b3ab6e9dce9187a7c
    archive=$(mktemp)
    fetch "https://codeload.github.com/jedisct1/webassembly-benchmarks/tar.gz/$rev" "$archive" \
      3832487f78806580fb79fec0acb18ddb99e7761d732a0a3ab5acd8e3a5c3361c
    tar -xzf "$archive" --strip-components=3 -C "$sodium/testdata" --wildcards '*/2022-12/wasm/*.wasm'
    sha256sum "$sodium"/testdata/*.wasm >"$report/modules.sha256"
    ;;
  *) echo "unknown suite $suite" >&2; exit 1 ;;
esac

go test -count=1 -list "$bench" "${packages[@]}" | grep '^Benchmark' >"$report/expected.txt"
go test -count=1 -timeout=40m -p=1 -run '^$' -bench "$bench" -benchmem \
  -benchtime="$duration" "${packages[@]}" 2>&1 | tee "$report/bench.log"

# Keep the five WASI wrappers alongside equivalent proxy and guest workloads.
if [[ $suite == wazero ]]; then
  echo BenchmarkGoEngineWASI >>"$report/expected.txt"
  echo BenchmarkWASIGuest >>"$report/expected.txt"
  go test -count=1 -tags=wazero_goengine -timeout=15m -run '^$' \
    -bench '^(BenchmarkGoEngineWASI|BenchmarkWASIGuest)$' -benchmem -benchtime="$duration" \
    ./imports/wasi_snapshot_preview1 2>&1 | tee -a "$report/bench.log"
else
  python3 "$(dirname "$0")/probe.py" "$suite" "$report"
fi
