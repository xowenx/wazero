"""Convert the MoonBit benchmark log to a CSV and a GitHub job summary."""

import csv
import hashlib
import os
import re
import subprocess
import sys
from decimal import Decimal
from pathlib import Path
from statistics import median

ENGINES = ("interpreter", "wazevo", "goengine")
TRIALS = range(1, 6)
FIELDS = (
    "trial", "engine", "compile_ns", "compile_to_first_result_ns",
    "one_ns_per_call", "one_bytes_per_call", "one_allocs_per_call",
    "loop_ns_per_call", "loop_bytes_per_call", "loop_allocs_per_call",
)


def nanoseconds(duration):
    # time.Duration.String can emit a composite value such as 1m2.3s.
    factors = {"m": 60_000_000_000, "s": 10**9, "ms": 10**6, "µs": 10**3, "ns": 1}
    parts = re.findall(r"(\d+(?:\.\d+)?)(ns|µs|ms|s|m)", duration)
    if not parts or "".join(n + u for n, u in parts) != duration:
        raise ValueError(f"Invalid duration {duration!r}")
    return int(sum(Decimal(n) * factors[u] for n, u in parts))


def parse(log):
    records = {}
    trial = engine = None
    for line in log.splitlines():
        if line.startswith("Trial "):
            trial, engine = int(line.split()[1]), None
            continue
        if line.startswith("=== RUN   TestGoEngineMoonBit/"):
            engine = line.split("/")[-1].strip()
            continue
        if match := re.search(r" compile=(\S+) compile_to_first_result=(\S+)", line):
            key = (trial, engine, "cold")
            data = tuple(nanoseconds(d) for d in match.groups())
        elif match := re.fullmatch(
            r"BenchmarkGoEngineMoonBit/(\w+)/(one|loop)(?:-\d+)?\s+"
            r"\d+\s+([\d.]+) ns/op\s+(\d+) B/op\s+(\d+) allocs/op\s*", line
        ):
            name, work, ns, size, allocs = match.groups()
            key = (trial, name, work)
            data = (float(ns), int(size), int(allocs))
        else:
            continue
        if key in records or key[0] not in TRIALS or key[1] not in ENGINES:
            raise ValueError(f"Unexpected or duplicate measurement {key}")
        records[key] = data

    rows = []
    for trial in TRIALS:
        for engine in ENGINES:
            row = [trial, engine]
            for kind in ("cold", "one", "loop"):
                key = (trial, engine, kind)
                if key not in records:
                    raise ValueError(f"Missing measurement {key}")
                row.extend(records[key])
            rows.append(row)
    return rows


def summarize(rows):
    lines = [
        "## GoEngine performance",
        "",
        "Five fresh processes, warm Go build cache, identical MoonBit Wasm input. "
        "Times are medians on this runner. No latency thresholds are applied.",
        "",
        "| Engine | Compile (ms) | Through first result (ms) | 1 step (ns) | "
        "4,096 steps (µs) | Allocs/call (1 / 4,096) |",
        "| --- | ---: | ---: | ---: | ---: | ---: |",
    ]
    for engine in ENGINES:
        values = [r[2:] for r in rows if r[1] == engine]
        compile_ns, first, one, _, alloc1, loop, _, alloc2 = map(median, zip(*values))
        lines.append(
            f"| {engine} | {compile_ns / 1e6:.2f} | {first / 1e6:.2f} | {one:.2f} | "
            f"{loop / 1e3:.2f} | {alloc1} / {alloc2} |"
        )
    return "\n".join(lines) + "\n"


def verified_inputs(log):
    fixtures = Path(__file__).resolve().parents[2] / "examples/goengine/testdata"
    values = {p: hashlib.sha256((fixtures / p).read_bytes()).hexdigest()
              for p in ("limit.wasm", "limit.mvp.wasm")}
    expected = {(trial, engine, name) for trial in TRIALS for engine in ENGINES for name in values}
    trial = engine = None
    for line in log.splitlines():
        if line.startswith("Trial "):
            trial, engine = int(line.split()[1]), None
        if line.startswith("=== RUN   TestGoEngineMoonBit/"):
            engine = line.split("/")[-1].strip()
        if match := re.search(r" input=(\S+) sha256=(\w+) phase=(\w+)(?: diagnostic=(.*))?$", line):
            name, digest, phase, diagnostic = match.groups()
            key = trial, engine, name
            if key not in expected or digest != values[name]:
                raise ValueError(f"Unexpected or duplicate fixture {key} {digest}")
            expected.remove(key)
            blocked = name == "limit.wasm" and engine == "goengine"
            if (phase, bool(diagnostic)) != (("lower", True) if blocked else ("execute", False)):
                raise ValueError(f"Unexpected result {line}")
            yield [trial, engine, name, digest, phase, diagnostic]
    if expected:
        raise ValueError(f"Missing fixture results: {sorted(expected)}")


def main(directory):
    log = (directory / "measure.log").read_text(encoding="utf-8")
    rows = parse(log)
    with (directory / "inputs.csv").open("w", newline="", encoding="utf-8") as out:
        writer = csv.writer(out, lineterminator="\n")
        writer.writerow(["trial", "engine", "input", "sha256", "phase", "diagnostic"])
        writer.writerows(verified_inputs(log))
    with (directory / "measurements.csv").open("w", newline="", encoding="utf-8") as out:
        writer = csv.writer(out, lineterminator="\n")
        writer.writerow(FIELDS)
        writer.writerows(rows)
    summary = summarize(rows)
    summary += ("\nTimings use limit.mvp.wasm. The original limit.wasm is checked separately. "
                "GoEngine rejects memory.fill during lowering. See inputs.csv for both fingerprints and results.\n")
    if os.environ.get("GITHUB_ACTIONS") == "true":
        revision = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip()
        summary += f"\nTested commit: `{revision}`\n"
    (directory / "summary.md").write_text(summary, encoding="utf-8")


if __name__ == "__main__":
    main(Path(sys.argv[1]))
