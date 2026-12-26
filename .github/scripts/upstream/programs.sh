#!/usr/bin/env bash
# Build the original 14 modules and a second, independently checked smoke set.
# Usage: bash .github/scripts/upstream/programs.sh /absolute/report/directory
set -euo pipefail
source "$(dirname "$0")/setup.sh"
report=$1
scripts=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$report"/{,smoke/}{wasm,wasm-gc}
install_moonbit wasm,wasm-gc
rev=6327bf882f1ca060e236727cd96b80e7f42627f2
work=$(mktemp -d)
(
  cd "$work"
  fetch "https://codeload.github.com/moonbitlang/benchmark/tar.gz/$rev" benchmark.tar.gz \
    62fb20c9d2c0d67cb95dfddd903dbc0e4f68591bc6699edfea46b9dec24dfb4c
  tar -xzf benchmark.tar.gz --strip-components=1
  # The 2024 manifests and entrypoint predate the current compiler. Keep
  # the bodies, assertions, input sizes and FFT's math imports intact.
  mkdir src
  echo 'name = "benchmark"' >src/moon.mod
  for file in */*.mbt; do
    dir=$(dirname "$file")
    mkdir "src/$dir"
    if [[ $dir == lib ]]; then
      touch src/lib/moon.pkg
    else
      echo 'pkgtype(kind: "foreign_library")' >"src/$dir/moon.pkg"
      if grep -q '@lib\.' "$file"; then
        echo 'import { "benchmark/lib" }' >>"src/$dir/moon.pkg"
      fi
      grep -q '^fn init {' "$file"
    fi
    sed -E 's/^fn init \{/#export_name("run")\npub fn run() -> Unit {/;
            s/^pub fn todo\[T\]/pub fn[T] todo/;
            s/^((pub )?fn (assert|fft|test_|qsort2?)\(.*\)) \{/\1 -> Unit {/;
            s/\bis\b/stride_base/g' "$file" >"src/$file"
  done
  cp -R src smoke
  python3 "$scripts/smoke.py" smoke
  for tree in src smoke; do
    dest=$report
    if [[ $tree == smoke ]]; then dest="$report/smoke"; fi
    (
      cd "$tree"
      moon build --target wasm,wasm-gc --release --frozen
      for target in wasm wasm-gc; do
        for dir in */moon.pkg; do
          program=$(dirname "$dir")
          if [[ $program != lib ]]; then
            cp "_build/$target/release/build/$program/$program.wasm" "$dest/$target/"
          fi
        done
      done
    )
    (cd "$dest" && sha256sum wasm*/*.wasm >modules.sha256)
  done
)

# Preserve a real GC smoke input for the struct / array milestones. Selecting
# wasm-gc alone does not guarantee that the optimizer kept any GC operations.
moon-wasm-opt "$report/wasm-gc/soli.wasm" --all-features --print -o /dev/null >"$work/soli.wat"
grep -Eo '\((array|struct)\.[_a-z]+' "$work/soli.wat" | sort | uniq -c >"$report/gc-opcodes.log"
for op in struct.new struct.get array.new array.get array.set; do
  grep -Fq "($op" "$report/gc-opcodes.log"
done
