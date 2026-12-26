"""Check upstream coverage and create artifacts from the runners' own output."""

import csv
import json
import os
import re
import subprocess
import sys
from collections import Counter
from pathlib import Path


def expect(condition, message):
    if not condition:
        raise ValueError(message)


def unit_tests(out):
    """Stream go test -json. Keep case results and reasons without printing every assertion."""
    specs, instantiated, last = {}, set(), {}
    totals = Counter()
    with (out / "tests.csv").open("w", newline="") as handle:
        writer = csv.writer(handle)
        writer.writerow(["package", "test", "status", "detail"])
        for line in sys.stdin:
            event = json.loads(line)
            package = event.get("Package", "")
            test = event.get("Test", "")
            action = event["Action"]
            key = (package, test)
            if action in ("output", "build-output"):
                text = event.get("Output", "").strip()
                if text and not text.startswith(("===", "---")):
                    last[key] = text
                if not test or action == "build-output":
                    print(text)
                continue
            if action not in ("pass", "skip", "fail") or not test:
                continue
            detail = last.pop(key, "")
            writer.writerow([package, test, action, "" if action == "pass" else detail])
            if action == "fail":
                print(package, test, detail, file=sys.stderr)
            if "/" not in test:
                totals[action] += 1
            parts = test.split("/")
            if parts[0] in ("TestGoEngineCoreV1", "TestGoEngineCoreV2"):
                depth = 2
            elif parts[0] == "TestGoEngineProposals":
                depth = 3
            else:
                continue
            if len(parts) == depth:
                specs[test] = action
            if len(parts) == depth + 2 and parts[depth] == "module" and action == "pass":
                instantiated.add("/".join(parts[:depth]))
    expected = len(list(Path("internal/integration_test/spectest").glob("*/testdata/*.json")))
    expect(len(specs) == expected > 0, f"{len(specs)} of {expected} GoEngine scripts accounted for")
    passed = {name for name, result in specs.items() if result == "pass"}
    counts = Counter(specs.values())
    return (
        f"## Tagged Go tests\n\nTop-level tests: {totals['pass']} passed, {totals['skip']} skipped, "
        f"{totals['fail']} failed. See tests.csv for subtests and skip reasons.\n\n"
        f"GoEngine spec scripts: {len(specs)} total, {len(passed & instantiated)} passed with "
        f"module instantiation, {len(passed - instantiated)} passed without a module command, "
        f"{counts['skip']} skipped, {counts['fail']} failed. A script can contain multiple assertions.\n"
    )


def moonbit(out, target, mode="full"):
    expect(mode in ("fast", "full"), f"unknown core mode {mode}")
    kinds = ("test", "bench") if mode == "full" else ("test",)
    with (out / "drivers.tsv").open() as handle:
        drivers = Counter(row["kind"] for row in csv.DictReader(handle, delimiter="\t"))
    expect(set(drivers) == set(kinds), f"unexpected driver coverage: {drivers}")
    rows = []
    for kind in kinds:
        log = (out / f"{kind}.log").read_text()
        matches = re.findall(r"^Total tests: .*", log, re.MULTILINE)
        expect(len(matches) == 1, f"missing or ambiguous moon {kind} result")
        counts = Counter({k.strip(): int(v) for k, v in re.findall(r"([\w ]+): (\d+)", matches[0])})
        total = counts.pop("Total tests")
        expect(counts["passed"] > 0 and not counts["failed"] and total == sum(counts.values()), matches[0])
        rows.append(f"| {kind} | {total} | {counts['passed']} | {counts['skipped']} | "
                    f"{counts['unsupported']} | {counts['failed']} |")
    scope = "Tests and benchmarks" if mode == "full" else "Tests only (benchmarks run in full CI)"
    disabled = " and ".join(f"{drivers[k]} {k} drivers" for k in kinds)
    return (
        f"## MoonBit core · {target}\n\n{scope} on moonrun in release mode. "
        "The upstream runner classifies skips and unsupported tests.\n\n"
        f"GoEngine disabled for {disabled}. All require the moonrun host interface "
        "__moonbit_fs_unstable (see drivers.tsv).\n\n"
        "| Suite | Total | Passed | Skipped | Unsupported | Failed |\n"
        "| --- | ---: | ---: | ---: | ---: | ---: |\n" + "\n".join(rows) + "\n"
    )


def benchmarks(out, suite):
    rows = {}
    reason = ""
    for line in (out / "bench.log").read_text().splitlines():
        # A successful go test with no matching benchmarks is not coverage.
        if match := re.match(r"^(Benchmark\S+?)(?:-\d+)?\s+(\d+)\s+([\d.]+) ns/op.*?"
                             r"(\d+) B/op\s+(\d+) allocs/op", line):
            name, iterations, ns, size, allocs = match.groups()
            expect(name not in rows and int(iterations) > 0, line)
            rows[name] = ["pass", iterations, ns, size, allocs, ""]
        elif line.startswith("--- SKIP: Benchmark"):
            name = line.split()[2]
            expect(name not in rows and reason, line)
            rows[name] = ["skip", "", "", "", "", reason]
            reason = ""
        elif "programs_test.go:" in line:
            reason = line.strip()
    with (out / "benchmarks.csv").open("w", newline="") as handle:
        writer = csv.writer(handle)
        writer.writerow(["benchmark", "status", "iterations", "ns/op", "B/op", "allocs/op", "detail"])
        for name, row in rows.items():
            writer.writerow([name, *row])
    if suite == "programs":
        return programs(out, rows)
    expected = set((out / "expected.txt").read_text().splitlines())
    measured = {name.split("/")[0] for name, row in rows.items() if row[0] == "pass"}
    expect(expected == measured and expected, f"benchmark mismatch: {expected ^ measured}")
    if suite == "wazero":
        stock = {name.removeprefix("Benchmark_") for name in rows if name.startswith("Benchmark_")}
        native = {name.removeprefix("BenchmarkGoEngineWASI/") for name in rows
                  if name.startswith("BenchmarkGoEngineWASI/")}
        expect(stock == native and stock, f"WASI coverage differs: {stock ^ native}")
    if suite in ("zig", "wasip1"):
        group = next(iter(expected))
        folder = "zig" if suite == "zig" else "go"
        suffix = "*.wasm" if suite == "zig" else "*.test"
        files = Path("internal/integration_test/stdlibs/testdata", folder).glob(suffix)
        cases = {f"{group}/{stage}/{file.name}" for file in files for stage in ("Compile", "Run")}
        expect(set(rows) == cases, f"missing or unexpected results: {set(rows) ^ cases}")
    if suite == "libsodium":
        expect(len(rows) == 61, f"expected all 61 registered libsodium cases, saw {len(rows)}")
    mode = "100 ms per case" if suite == "wazero" else "one iteration per case"
    return (f"## wazero · {suite}\n\n{len(expected)} benchmark functions, {len(rows)} results, "
            f"{mode}. Raw Go benchmark output and allocations are in the artifact.\n")


ENGINES = ("interpreter", "wazevo", "goengine")


def reference(out, smoke=False):
    ref = {}
    compiled = set()
    for line in (out / "node.log").read_text().splitlines():
        if line.endswith(" COMPILED"):
            target, file, _ = line.split()
            compiled.add(f"{target}/{Path(file).stem}")
        elif " PASS " in line:
            target, file, _, ms, _ = line.split()
            name = f"{target}/{Path(file).stem}"
            expect(name not in ref, f"duplicate V8 result: {name}")
            ref[name] = ms
    expect(len(ref) == 14, f"expected 14 V8 results, got {len(ref)}")
    expect(compiled == (set(ref) if smoke else set()), "unexpected V8 compile coverage")
    return ref


def smoke_tests(out):
    ref = reference(out, smoke=True)
    expected = {f"{e}/{p}/{phase}" for p in ref for e in ENGINES for phase in ("compile", "smoke")}
    rows, details = {}, {}
    with (out / "tests.jsonl").open() as events:
        for line in events:
            event = json.loads(line)
            action = event["Action"]
            name = event.get("Test", "").removeprefix("TestMoonBitPrograms/")
            expect(action != "fail", f"failed smoke test: {name}")
            if not name.endswith(("/compile", "/smoke")):
                continue
            if action == "output" and "programs_test.go:" in event["Output"]:
                details[name] = event["Output"].strip()
            if action in ("pass", "skip"):
                expect(name not in rows, f"duplicate result: {name}")
                expect(action == "pass" or name in details, f"missing skip reason: {name}")
                rows[name] = action
    expect(set(rows) == expected, f"smoke mismatch: {set(rows) ^ expected}")
    with (out / "tests.csv").open("w", newline="") as handle:
        writer = csv.writer(handle)
        writer.writerow(["engine", "target", "program", "phase", "status", "detail"])
        for name, result in sorted(rows.items()):
            writer.writerow([*name.split("/"), result, details.get(name, "")])
    lines = ["## MoonBit program checks", "",
             "V8 compiled all 14 originals and ran all 14 smoke modules. "
             "Skips require a matching compiler error. See smoke/tests.csv for each case.", "",
             "| Check | Passed | Skipped |", "| --- | ---: | ---: |"]
    for phase, label in (("compile", "Original inputs · compile"), ("smoke", "Smoke inputs · run")):
        counts = Counter(v for k, v in rows.items() if k.endswith("/" + phase))
        lines.append(f"| {label} | {counts['pass']} | {counts['skip']} |")
    return "\n".join(lines) + "\n"


def programs(out, rows):
    ref = reference(out)
    expected = {f"BenchmarkMoonBitPrograms/{e}/{p}" for p in ref for e in ENGINES}
    expect(set(rows) == expected, f"program mismatch: {set(rows) ^ expected}")
    lines = [
        "## MoonBit benchmark programs", "",
        "One full run per module, in milliseconds. Compilation and instantiation excluded. "
        "Skips require a matching compile error. The wasm-gc loop has no GC types.", "",
        "| Target / program | Node / V8 | Interpreter | wazevo | GoEngine |",
        "| --- | ---: | ---: | ---: | ---: |",
    ]
    for name, duration in ref.items():
        cells = [name, duration]
        for engine in ENGINES:
            status, _, ns, *_ = rows[f"BenchmarkMoonBitPrograms/{engine}/{name}"]
            cells.append(f"{float(ns) / 1e6:.3f}" if status == "pass" else "skip")
        lines.append("| " + " | ".join(cells) + " |")
    return "\n".join(lines) + "\n"


if __name__ == "__main__":
    suite, path, *args = sys.argv[1:]
    directory = Path(path)
    directory.mkdir(parents=True, exist_ok=True)
    if suite == "tests":
        summary = unit_tests(directory)
    elif suite == "core":
        summary = moonbit(directory, *args)
    elif suite == "smoke":
        summary = smoke_tests(directory)
    else:
        summary = benchmarks(directory, suite)
    if os.environ.get("GITHUB_ACTIONS") == "true":
        revision = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip()
        summary += f"\nTested commit: `{revision}`\n"
    (directory / "summary.md").write_text(summary)
    print(summary)
