"""Verify RFC evidence offline. Does not invoke the proposed GoEngine GC path."""

import argparse
import csv
import hashlib
import json
import os
import shutil
import statistics
import subprocess
import sys
import tempfile
from collections import Counter
from pathlib import Path

DATA = Path(__file__).resolve().parent / "testdata"


def require(ok, message):
    if not ok:
        raise ValueError(message)


def read_csv(path):
    with path.open(encoding="utf-8", newline="") as file:
        return list(csv.DictReader(file))


def run(*argv, cwd):
    return subprocess.check_output(argv, cwd=cwd, text=True)


def rebuild_fixtures(work):
    fixtures = work / "fixtures"
    for source in sorted(fixtures.glob("*.wat")):
        run("moon-wasm-opt", source, "--all-features", "-o", source.with_suffix(".wasm"), cwd=work)
    moon = fixtures / "moonbit"
    run("moon", "build", "--target", "wasm-gc", "--release", "--frozen", cwd=moon)
    shutil.copy(moon / "_build/wasm-gc/release/build/cell.wasm", fixtures)


def check_inputs(work):
    cases = read_csv(DATA / "expected.csv")
    files = {p.relative_to(work).as_posix(): p for p in work.rglob("*.wasm") if "_build" not in p.parts}
    require(len(cases) == len(files) == 36, "expected 31 custom and five official inputs")
    require({c["path"] for c in cases} == set(files), "fixture inventory changed")
    for case in cases:
        path = files[case["path"]]
        require(hashlib.sha256(path.read_bytes()).hexdigest() == case["sha256"], str(path))
    print("OK 36 Wasm fingerprints")
    return cases


def check_oracles(work, cases):
    actual = json.loads(run("node", "--expose-gc", "reference.mjs", cwd=work))
    recorded = json.loads((DATA / "reference.json").read_text())
    for key in ("executable", "invalid", "unsupported", "checks"):
        require(actual[key] == recorded[key], f"reference changed for {key}")
    require(len(actual["checks"]) == 55, "reference checks missing")
    groups = {
        "run": "executable",
        "malformed": "invalid",
        "invalid": "invalid",
        "unsupported": "unsupported",
    }
    for case in cases:
        path = Path(case["path"])
        if path.parts[0] == "fixtures":
            name = path.relative_to("fixtures").with_suffix("").as_posix()
            require(name in actual[groups[case["group"]]], f"incorrect group for {name}")
    print("OK", actual["runtime"], "V8", actual["v8"], "54 observations plus the i31 control")

    inventory = read_csv(DATA / "official/struct.csv")
    counts = Counter(item["v02"] for item in inventory)
    require(len({row["line"] for row in inventory}) == 31, "check struct.wast line inventory")
    require(counts == {"required": 7, "source-only": 2, "deferred": 22}, "unexpected scope")
    for row in inventory:
        if row["v02"] == "required":
            require((work / "official" / row["vector_or_reason"]).is_file(), row["line"])
    log = run("node", "official/verify.mjs", cwd=work)
    lines = [line.split()[0] for line in log.splitlines()]
    require(lines == ["36", "40", "58", "132", "163", "164"], "expected six official assertions")
    print("OK four invalid modules and two null traps from struct.wast")


def check_frontend(work, repo):
    # Overlay one diagnostic test onto the checkout. Never patch the Go source.
    virtual = repo / "internal/wasm/binary/milestone_probe_test.go"
    require(not virtual.exists(), f"test file collision at {virtual}")
    fixture = DATA / "baseline/inspect_test.go"
    config = work / "overlay.json"
    config.write_text(json.dumps({"Replace": {str(virtual): str(fixture)}}))
    env = {
        **os.environ,
        "GOWORK": "off",
        "GOTOOLCHAIN": "local",
        "PROBE_FIXTURES": str(work / "fixtures"),
    }
    output = subprocess.check_output(
        [
            "go",
            "test",
            "-v",
            "-count=1",
            "-overlay",
            config,
            "-run",
            "^TestRFCInputStages$",
            "./internal/wasm/binary",
        ],
        cwd=repo,
        env=env,
        text=True,
    )
    rows = [line.split("\t")[1:] for line in output.splitlines() if line.startswith("RFC\t")]
    with (DATA / "baseline/decoder.tsv").open() as file:
        expected = list(csv.reader(file, delimiter="\t"))[1:]
    require(len(rows) == 31 and rows == expected, "v0.1 decoder or validator diagnostics differ")
    print("OK v0.1 DecodeModule and Validate diagnostics for 31 inputs")


def check_timings():
    rows = read_csv(DATA / "baseline/compiler.csv")
    modes = ("stock", "reuse")
    modules = ("first_fac", "new_limit", "cached_limit")
    expected = {(n, m, case) for n in range(9) for m in modes for case in modules}
    keys = {(int(row["trial"]), row["mode"], row["name"]) for row in rows}
    require(keys == expected and len(rows) == len(keys), "missing or duplicated timing sample")
    for row in rows:
        builds = row["name"] == "first_fac" or (row["name"] == "new_limit" and row["mode"] == "stock")
        require(bool(row["build compiler"]) == builds, "unexpected compiler build")
        require(bool(row["link plugin"]) == (row["name"] != "cached_limit"), "unexpected link stage")
    for mode in modes:
        for case in modules:
            sample = [r for r in rows if int(r["trial"]) and r["mode"] == mode and r["name"] == case]
            total = statistics.median(int(r["total"]) for r in sample)
            print(f"{mode} / {case} / median(n=8) {total / 1e6:.2f} ms")
            if case == "new_limit":
                link = statistics.median(int(r["link plugin"]) for r in sample)
                print(f"  link plugin {link / 1e6:.2f} ms")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--rebuild", action="store_true", help="also rebuild WAT and MoonBit seed binaries"
    )
    parser.add_argument("--baseline", type=Path, help="inspect the v0.1 wazero checkout at this path")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as tmp:
        work = Path(tmp) / "review"
        shutil.copytree(DATA, work, ignore=shutil.ignore_patterns("_build", "__pycache__"))
        if args.rebuild:
            rebuild_fixtures(work)
        run(sys.executable, "vectors.py", cwd=work)
        cases = check_inputs(work)
        check_oracles(work, cases)
        check_timings()
        if args.baseline:
            check_frontend(work, args.baseline.resolve())
    print("PASS reference material. GoEngine v0.2 is still a proposal.")


if __name__ == "__main__":
    main()
