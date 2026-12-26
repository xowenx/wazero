"""Check upstream coverage and create artifacts from the runners' own output."""

import csv
import json
import os
import re
import subprocess
import sys
from collections import Counter, defaultdict
from pathlib import Path

import inventory


def expect(condition, message):
    if not condition:
        raise ValueError(message)


def unit_tests(out):
    """Stream go test -json. Keep case results and reasons without printing every assertion."""
    specs, instances, last = {}, Counter(), {}
    totals, cases, engine_cases = Counter(), {}, {}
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
                if test.startswith("TestGoEngineUpstream/") and "GOENGINE_CASE " in text:
                    expect(test not in engine_cases, f"duplicate Engine case {test}")
                    engine_cases[test] = text.split("GOENGINE_CASE ", 1)[1]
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
            level = "top" if "/" not in test else "child"
            totals[level, action] += 1
            if test.startswith(("TestGoEngineUpstream/", "TestGoEngineBenchmarkInputs/",
                                "TestGoEngineFuzzCases/", "TestGoEngine2078ListenerBlocker")):
                cases[test] = action, detail
            parts = test.split("/")
            if parts[0] in ("TestGoEngineCoreV1", "TestGoEngineCoreV2"):
                depth = 2
            elif parts[0] == "TestGoEngineProposals":
                depth = 3
            else:
                continue
            if len(parts) == depth:
                specs[test] = action, detail
            if len(parts) == depth + 2 and parts[depth] == "module" and action == "pass":
                instances["/".join(parts[:depth])] += 1
    inventory.verify("tests", out / "tests.csv")
    lines = ["## Tagged Go tests", "",
             "| Level | Passed | Skipped | Failed |", "| --- | ---: | ---: | ---: |"]
    for level in ("top", "child"):
        lines.append(f"| {level} | {totals[level, 'pass']} | {totals[level, 'skip']} | {totals[level, 'fail']} |")
    lines.extend(["", "### GoEngine · stateful scripts and upstream cases", ""])
    lines.extend(coverage(out, specs, instances, cases, engine_cases))
    return "\n".join(lines) + "\n"


def coverage(out, specs, instances, cases, engine_cases):
    root = Path("internal/integration_test/spectest")
    files = {(p.parent.parent.name, p.stem): p for p in root.glob("*/testdata/*.json")}
    counts = Counter()
    dependencies, milestones = defaultdict(set), defaultdict(set)
    with (out / "probes.csv").open() as handle:
        for row in csv.DictReader(handle):
            if row["suite"] == "spec":
                script = (row["target"], row["script"])
                if row["dependencies"]:
                    dependencies[script].update(row["dependencies"].split("|"))
                    milestones[script].add(row["target_milestone"])
    with (out / "coverage.csv").open("w", newline="") as handle:
        writer = csv.writer(handle)
        writer.writerow(["suite", "engine", "target", "case", "status", "instantiated",
                         "module_commands", "detail", "known_dependencies", "review_milestone"])
        for key, (result, detail) in sorted(specs.items()):
            parts = key.split("/")
            target = parts[1] if len(parts) == 3 else parts[0][-2:].lower()
            case = parts[-1].removesuffix(".wast")
            script = files.pop((target, case))
            cmds = json.loads(script.read_text())["commands"]
            total = sum(c["type"] == "module" and c["filename"].endswith(".wasm") for c in cmds)
            executed = instances[key]
            if result == "pass":
                expect(total == executed, f"{key} instantiated {executed} of {total}")
                status = "instantiated" if executed else "negative-only"
            else:
                expect(executed == 0, f"unexpected partial script {key}")
                status = "text-only" if "text-only" in detail else "checked blocker"
            counts["spec", status] += 1
            counts["spec", "commands"] += total
            deps = dependencies[target, case]
            review = ""
            if status == "text-only":
                deps.add("WAT")
                review = "v1.0"
            elif status == "checked blocker":
                expect(deps, f"missing script blocker: {key}")
                review = max(milestones[target, case])
            writer.writerow(["spec", "goengine", target, case, status, executed, total,
                             detail if result == "skip" else "", "|".join(sorted(deps)), review])
        expect(not files, f"missing scripts: {sorted(files)}")
        expect(len(engine_cases) == 51 and engine_cases.keys() <= cases.keys(),
               f"review upstream Engine cases: {len(engine_cases)} results")
        for key, (result, detail) in sorted(cases.items()):
            parts = key.split("/")
            status = "pass" if result == "pass" else "disabled"
            info = detail if result == "skip" else ""
            if key in engine_cases:
                suite, target = "engine", parts[1]
                if result == "pass" and any(k.startswith(key + "/") and k not in engine_cases and r == "skip"
                                            for k, (r, _) in cases.items()):
                    status, info = "partial", "see child skips in tests.csv"
            elif parts[0] == "TestGoEngineFuzzCases" and len(parts) == 2:
                suite, target = "fuzz", "Core V2"
            elif key == "TestGoEngine2078ListenerBlocker":
                suite, target = "fuzz", "nodiff"
                status, info = "checked blocker", "2078 requires function listeners"
            elif parts[0] == "TestGoEngineBenchmarkInputs":
                suite, target, status = "benchmark-input", "Core V2", "checked blocker"
            else:
                continue
            counts[suite, status] += 1
            name = engine_cases.get(key, "2078" if target == "nodiff" else parts[-1])
            review = ""
            if status != "pass":
                review = "v0.5"
                if name == "module memory":
                    review = "v0.3"
                elif suite == "benchmark-input" or status == "partial" or name in {
                    "lookup function", "close table importing module", "close table exporting module",
                    "user-defined primitive in host func",
                }:
                    review = "v0.4"
            writer.writerow([suite, "goengine", target, name, status, "", "", info, "", review])
    return [
        f"- {len(specs)} scripts. {counts['spec', 'instantiated']} with module instantiation, "
        f"{counts['spec', 'negative-only']} contained only negative cases, "
        f"{counts['spec', 'checked blocker']} checked compile blockers, "
        f"{counts['spec', 'text-only']} text-only.",
        f"- {sum(instances.values())}/{counts['spec', 'commands']} module commands instantiated in stateful scripts. "
        "Independent front-end probes in probes.csv have a different denominator.",
        f"- Upstream Engine cases: {counts['engine', 'pass']} complete, {counts['engine', 'partial']} partial, "
        f"{counts['engine', 'disabled']} disabled.",
        f"- Fuzz cases: {counts['fuzz', 'pass']} cases replayed with upstream assertions, "
        f"{counts['fuzz', 'checked blocker']} checked listener blocker. "
        "See coverage.csv for execution status and tests.csv for individual assertions.",
    ]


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
        baseline = {("wasm", "test"): (10286, 10271, 15, 0), ("wasm-gc", "test"): (9875, 9642, 15, 218),
                    ("wasm", "bench"): (840, 840, 0, 0), ("wasm-gc", "bench"): (831, 831, 0, 0)}
        expect((total, counts["passed"], counts["skipped"], counts["unsupported"]) == baseline[target, kind],
               f"review MoonBit core {target}/{kind} result: {matches[0]}")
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
    inventory.verify(suite, out / "benchmarks.csv")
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
            name = f"{target}/{Path(file).stem}"
            expect(name not in compiled, f"duplicate V8 compile: {name}")
            compiled.add(name)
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
        # Match each phase independently to the reviewed full-input statuses.
        inventory.verify_rows("programs", (
            {"benchmark": "BenchmarkMoonBitPrograms/" + name.rsplit("/", 1)[0],
             "status": result, "detail": details.get(name, "")}
            for name, result in rows.items() if name.endswith("/" + phase)))
        for engine in ENGINES:
            counts = Counter(v for k, v in rows.items() if k.startswith(engine + "/") and k.endswith("/" + phase))
            lines.append(f"| {label} · {engine} | {counts['pass']} | {counts['skip']} |")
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
    lines.append("")
    for engine in ENGINES:
        passed = sum(rows[f"BenchmarkMoonBitPrograms/{engine}/{name}"][0] == "pass" for name in ref)
        lines.append(f"- {engine}: {passed}/{len(ref)} executed, {len(ref)-passed} checked blockers")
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
