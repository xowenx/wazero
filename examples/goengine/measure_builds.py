"""Measure first, different and resident plugins in fresh GoEngine processes.

Use --baseline /path/to/checkout for alternating, paired A/B trials. Both
checkouts must contain TestGoEngineBuildLifecycle. Reuse the Go build cache.
"""
import argparse
import csv
import hashlib
import json
import os
from pathlib import Path
from statistics import median
import subprocess
import sys
import tempfile

PACKAGE = Path("internal/engine/goengine")
STAGES = ("locate toolchain", "build compiler", "locate plugin dependencies",
          "compile IR", "link plugin", "open plugin")
MODULES = ("testdata/fac.wasm", "examples/goengine/testdata/limit.mvp.wasm")
PHASES = ("first", "different", "resident")


def run(repo, *args, **env):
    try:
        return subprocess.check_output(args, cwd=repo, text=True, env={**os.environ, **env})
    except subprocess.CalledProcessError as err:
        print(err.output, file=sys.stderr)
        raise


def records(output, marker):
    return [json.loads(line.split(marker, 1)[1]) for line in output.splitlines() if marker in line]


def trial(repo, exe, hashes):
    output = run(repo / PACKAGE, exe, "-test.run=^TestGoEngineBuildLifecycle$",
                 "-test.timeout=5m", GOENGINE_BUILD_CHILD="1")
    rows = records(output, "GOENGINE_BUILD ")
    if [r["phase"] for r in rows] != list(PHASES) or [r["sha256"] for r in rows] != [*hashes, hashes[1]]:
        raise ValueError(f"unexpected compilation evidence: {output}")
    for row in rows:
        times = row.pop("stages_ns")
        if times.keys() - set(STAGES) or sum(times.values()) > row["compile_ns"]:
            raise ValueError(f"inconsistent compiler stages: {times}")
        for stage in STAGES:
            row[stage.lower().replace(" ", "_") + "_ns"] = times.get(stage, "")
    return rows


def scale(repo, exe, out):
    output = run(repo / PACKAGE, exe, "-test.run=^TestCompileScale$", "-test.v",
                 "-test.timeout=10m", GOENGINE_SCALE="1")
    (out / "scale.log").write_text(output)
    rows = records(output, "GOENGINE_SCALE ")
    keys = {(r["group"], r["copies"]) for r in rows}
    if len(rows) != len(keys) or len(keys) != 12:
        raise ValueError(f"review scale inventory: {keys}")
    with (out / "scale.csv").open("w", newline="") as f:
        writer = csv.DictWriter(f, rows[0], lineterminator="\n")
        writer.writeheader()
        writer.writerows(rows)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path)
    parser.add_argument("--baseline", type=Path)
    parser.add_argument("--trials", type=int, default=8)
    parser.add_argument("--scale", action="store_true")
    args = parser.parse_args()
    if args.trials < 1:
        parser.error("positive --trials required")
    args.output.mkdir(parents=True, exist_ok=True)
    root = Path(__file__).resolve().parents[2]
    repos = {"baseline": args.baseline.resolve()} if args.baseline else {}
    repos["candidate"] = root
    os.environ.update(CGO_ENABLED="1", GOTOOLCHAIN="local", GOWORK="off", GOMAXPROCS="4")
    hashes = [hashlib.sha256((root / p).read_bytes()).hexdigest() for p in MODULES]
    revisions = {label: run(repo, "git", "rev-parse", "HEAD").strip() for label, repo in repos.items()}
    lines = ["## GoEngine compiler lifecycle", "", run(root, "go", "version").strip(),
             "", f"{args.trials} fresh processes per revision, warm Go build cache. "
             "First is fac.wasm, different and resident are limit.mvp.wasm in separate runtimes.",
             "", "| Revision | Phase | Median compile (ms) | Through first result (ms) | Compiler builds |",
             "| --- | --- | ---: | ---: | ---: |"]
    samples = []
    with tempfile.TemporaryDirectory() as tmp:
        for label, repo in repos.items():
            run(repo, "go", "test", "-c", "-tags=wazero_goengine", "-o", Path(tmp) / label,
                "./" + str(PACKAGE))
            trial(repo, Path(tmp) / label, hashes)  # excluded warmup
        with (args.output / "builds.csv").open("w", newline="") as f:
            for i in range(args.trials):
                for label in (repos if i % 2 == 0 else reversed(repos)):
                    for sample in trial(repos[label], Path(tmp) / label, hashes):
                        row = dict(trial=i+1, variant=label, revision=revisions[label], **sample)
                        if not samples:
                            writer = csv.DictWriter(f, row, lineterminator="\n")
                            writer.writeheader()
                        writer.writerow(row)
                        samples.append(row)
                    f.flush()
        if args.scale:
            scale(root, Path(tmp) / "candidate", args.output)
    for label in repos:
        for phase in PHASES:
            group = [s for s in samples if s["variant"] == label and s["phase"] == phase]
            compile_ms, first_ms = [median(s[k] for s in group)/1e6 for k in ("compile_ns", "compile_to_first_ns")]
            builds = sum(s["build_compiler_ns"] != "" for s in group)
            lines.append(f"| {label} {revisions[label][:8]} | {phase} | {compile_ms:.3f} | {first_ms:.3f} | {builds} |")
    if args.scale:
        lines += ["", "See scale.csv for per-process host and largest child peak RSS (KiB). "
                  "Each peak is independent. Scaled compilation does not exercise the original stress tests."]
    report = "\n".join(lines) + "\n"
    (args.output / "builds.md").write_text(report)
    print(report)


if __name__ == "__main__":
    main()
