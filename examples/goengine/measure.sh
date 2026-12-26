#!/bin/sh
# From any directory, run five fresh processes against the same checked-in
# MoonBit module. Each process measures its first compile before warming up.
set -eu
cd "$(dirname "$0")/../.."
export CGO_ENABLED=1 GOWORK=off GOTOOLCHAIN=local GOMAXPROCS=4
go version
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
go test -c -tags=wazero_goengine -o "$work/runtime.test" .
for trial in 1 2 3 4 5
do
    echo "Trial $trial"
    "$work/runtime.test" -test.v -test.run '^TestGoEngineMoonBit$' \
        -test.bench '^BenchmarkGoEngineMoonBit$' -test.benchmem -test.benchtime=500ms
done
