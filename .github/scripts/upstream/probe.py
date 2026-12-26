"""Inventory the CI job's own inputs and verify GoEngine's last reached phase.

Run from the repository root. Never instantiate a guest or reinterpret a
standalone command as the result of its stateful spectest script.
"""

import csv
import hashlib
import json
import lzma
import os
import re
import subprocess
import sys
import tempfile
from collections import Counter, defaultdict
from pathlib import Path

INTEGRATION = Path("internal/integration_test")
EXTERNAL = {"wasip1", "zig", "libsodium"}
PHASES = ("decode", "validate", "lower", "lower_ok")
KEY = ("suite", "target", "case", "kind")
BASELINE = Path(__file__).with_name("probe-baseline.csv")


def check(ok, message):
    if not ok:
        raise ValueError(message)


def index(rows, *fields):
    result = {}
    for row in rows:
        key = tuple(row[f] for f in fields)
        check(key not in result, f"duplicate {fields}: {key}")
        result[key] = row
    return result


def module(suite, target, name, kind, path, digest=None, imports=None):
    if digest is None:
        digest = hashlib.sha256(path.read_bytes()).hexdigest()
    check(re.fullmatch("[0-9a-f]{64}", digest), f"invalid SHA-256 for {name}")
    return dict(suite=suite, target=target, case=name, kind=kind, path=str(path.resolve()),
                sha256=digest, imports=imports)


def fixtures(tmp):
    for script in sorted((INTEGRATION / "spectest").glob("*/testdata/*.json")):
        for i, command in enumerate(json.loads(script.read_text())["commands"]):
            kind = command["type"]
            if kind not in ("module", "assert_unlinkable", "assert_uninstantiable"):
                continue
            name = command["filename"]
            if name.endswith(".wasm"):
                entry = module("spec", script.parents[1].name, name, kind, script.parent / name)
                yield dict(entry, script=script.stem, command_index=i, line=command["line"])
    for path in sorted((INTEGRATION / "fuzzcases/testdata").glob("*.wasm")):
        yield module("fuzz", "v2", path.name, "binary", path)
    dwarf = Path("internal/testing/dwarftestdata/testdata")
    for path in sorted(dwarf.glob("*/main.wasm*")):
        if path.suffix == ".xz":
            if path.with_suffix("").exists():
                continue  # Same preference as dwarftestdata.RustWasm.
            raw = lzma.decompress(path.read_bytes())
            path = tmp / "rust" / "main.wasm"
            path.parent.mkdir()
            path.write_bytes(raw)
        yield module("dwarf", "v2", f"{path.parent.name}/{path.name}", "binary", path)
    tinygo = INTEGRATION / "bench/testdata/case.wasm"
    yield module("tinygo", "v2", tinygo.name, "binary", tinygo)


def fingerprints(directory):
    entries = {}
    for line in (directory / "modules.sha256").read_text().splitlines():
        digest, name = line.split("  ", 1)
        check(re.fullmatch("[0-9a-f]{64}", digest) and name not in entries, f"bad manifest: {line}")
        entries[name] = digest
    return entries


def programs(out):
    for kind, folder in (("original", out), ("smoke", out / "smoke")):
        hashes = fingerprints(folder)
        files = {str(p.relative_to(folder)) for p in folder.glob("wasm*/*.wasm")}
        check(files == set(hashes), f"{kind} files differ from manifest: {files ^ hashes.keys()}")
        for name, digest in hashes.items():
            path = folder / name
            yield module("program", path.parent.name, path.stem, kind, path, digest)


def external(suite, out):
    # wazero.sh fingerprinted the inputs before running the stock benchmarks.
    # libsodium ships more binaries than the benchmark registers.
    hashes = fingerprints(out)
    selected = None
    if suite == "libsodium":
        names = re.findall(r"^BenchmarkLibsodium/(\w+)(?:-\d+)?\s+\d+\s+", (out / "bench.log").read_text(), re.M)
        selected = set(names)
        check(len(selected) == len(names), "duplicate libsodium results")
    for name, digest in hashes.items():
        path = Path(name)
        if selected is None:
            yield module(suite, "v2", path.name, "binary", path, digest)
        elif path.stem in selected:
            selected.remove(path.stem)
            yield module(suite, "v2", path.stem, "binary", path, digest)
    check(not selected, f"missing libsodium binaries: {selected}")


def core(out, target, mode):
    check(target in ("wasm", "wasm-gc") and mode in ("fast", "full"), "invalid core target or mode")
    root = Path(os.environ["MOON_HOME"], "lib/core/_build", target, "release")
    kinds = ("test", "bench") if mode == "full" else ("test",)
    files = {(kind, str(p.relative_to(root / kind))) for kind in kinds
             for p in (root / kind).rglob("*.wasm") if not p.name.startswith(".")}
    with (out / "drivers.tsv").open() as handle:
        drivers = index(csv.DictReader(handle, delimiter="\t"), "kind", "driver")
    check(files == set(drivers), f"driver inventory mismatch: {files ^ drivers.keys()}")
    for (kind, name), row in drivers.items():
        check(row["GoEngine"] == "disabled" and
              row["missing host interface"] == "__moonbit_fs_unstable.begin_read_string", name)
        yield module("core", target, name, kind, root / kind / name,
                     row["sha256"], json.loads(row["imports"]))


def inputs(suite, out, tmp, *args):
    if suite == "tests":
        return fixtures(tmp)
    if suite == "programs":
        return programs(out)
    if suite in EXTERNAL:
        return external(suite, out)
    if suite == "core":
        return core(out, *args)
    raise ValueError(f"unknown probe suite {suite}")


def inspect_modules(suite, out, tmp, *args):
    sources = index(inputs(suite, out, tmp, *args), *KEY)
    manifest = tmp / "inputs.json"
    manifest.write_text(json.dumps(list(sources.values())))
    raw = out / "probe-raw.jsonl"
    raw.unlink(missing_ok=True)
    subprocess.run(["go", "test", "-count=1", "-timeout=10m", "-run=^TestProbeModules$",
                    "-tags=wazero_goengine,wazero_goengine_probe", "./internal/engine/goengine"],
                   env={**os.environ, "GOENGINE_PROBE_INPUT": str(manifest),
                        "GOENGINE_PROBE_OUTPUT": str(raw)}, check=True)
    with raw.open() as handle:
        return verify_inputs(sources, map(json.loads, handle))


def verify_inputs(sources, rows):
    results = index(rows, *KEY)
    check(results.keys() == sources.keys(), f"wrong probe rows: {results.keys() ^ sources.keys()}")
    for key, p in results.items():
        src = sources[key]
        check(src["sha256"] == p["sha256"], f"{key}: wrong bytes, expected {src['sha256']}, got {p['sha256']}")
        check(p["phase"] in PHASES and bool(p["diagnostic"]) == (p["phase"] != "lower_ok"), key)
        public = "matched_rejection" if p["suite"] in EXTERNAL | {"core"} else "not_requested"
        check(p["public_check"] == public, f"{key}: missing public API check")
        if p["phase"] == "decode":
            # V8 can inspect GC and shared-memory modules even when the
            # configured wazero decoder cannot. No instantiation here.
            p["tables"] = p["elements"] = p["funcs"] = ""
            p["imports"] = src["imports"]
            if p["imports"] is None:
                data = Path(src["path"]).read_bytes()
                check(hashlib.sha256(data).hexdigest() == p["sha256"], f"changed import source: {key}")
                js = "const m = new WebAssembly.Module(require('fs').readFileSync(0));" \
                     "console.log(JSON.stringify(WebAssembly.Module.imports(m)))"
                p["imports"] = json.loads(subprocess.check_output(["node", "-e", js], input=data))
            p["import_source"] = "V8"
        elif src["imports"] is not None:
            check(p["imports"] == src["imports"], f"V8 and wazero imports differ: {key}")
            p["import_source"] = "wazero+V8"
        else:
            p["import_source"] = "wazero"
        check(isinstance(p["imports"], list), f"missing imports: {key}")
        p["imports"] = json.dumps(p["imports"], sort_keys=True, separators=(",", ":"))
        for column in ("script", "command_index", "line"):
            p[column] = src.get(column, "")
    return list(results.values())


# Review dates are a worklist. The declaration scan cannot establish what
# instructions might fail once an earlier blocker has been removed.
def review(p):
    suite, target, name = p["suite"], p["target"], p["case"]
    text = p["declared_features"] + " " + p["diagnostic"]
    deps = set()
    for pattern, dependency in (
        (r"\btable\b|element segment", "table"),
        (r"f32|f64", "float"),
        (r"passive|memory\.(copy|fill|init)|data\.drop", "bulk-memory"),
        (r"externref|funcref|\(ref |ref\.|call_ref", "reference-types"),
        (r"v128|opcode 0xfd", "SIMD"),
        (r"tag|exnref|try_table", "exceptions"),
        (r"shared|atomic", "threads"),
        (r"\brec\b", "recursive-types"),
    ):
        if re.search(pattern, text):
            deps.add(dependency)
    if suite == "spec" and target in ("extended-const", "tail-call", "typed-function-references"):
        deps.add(target)
    if suite == "dwarf":
        deps.add("DWARF-source-locations")
    if suite == "fuzz" and name == "2078.wasm":
        deps.add("function-listeners")  # Original nodiff logging oracle.
    if suite in EXTERNAL:
        deps.add("resource-review")
    if suite == "core":
        deps.add("moonrun-host")
        if target == "wasm-gc":
            # Common to all pinned test and bench drivers, checked with
            # moon-wasm-opt --all-features --print (see COVERAGE.md).
            deps.update(("GC-arrays", "GC-structs", "array.new_data", "call_ref", "exceptions",
                         "rec", "ref.as_non_null", "sub"))
    if suite == "program":
        # Additional requirements of the pinned workloads, including those
        # hidden by the first GC decode error. The GC loop is an integer control.
        if target == "wasm-gc" and name != "loop":
            deps.add("GC-arrays")
            if name in ("fft", "soli", "quicksort", "taku"):
                deps.add("GC-structs")
            if name == "soli":
                deps.add("passive-data")
        if name == "fft":
            deps.update(("float", "math.sin", "math.cos"))
        if name == "quicksort":
            deps.update(("rec", "sub", "call_ref") if target == "wasm-gc" else ("table", "call_indirect"))
        milestone = "v0.4" if name in ("fft", "quicksort") else "v0.3" if deps else "v0.1.2"
    elif deps - {"bulk-memory", "table", "float"}:
        milestone = "v0.5"
    elif deps & {"table", "float"}:
        milestone = "v0.4"
    else:
        milestone = "v0.3" if deps else "v0.1.1"
    check(deps or p["phase"] == "lower_ok", f"unclassified rejection: {p}")
    return "|".join(sorted(deps)), milestone


def write_csv(path, rows):
    with path.open("w", newline="") as handle:
        writer = csv.DictWriter(handle, list(rows[0]), lineterminator="\n")
        writer.writeheader()
        writer.writerows(rows)


def inventory(rows):
    # Hash sorted per-input identities and exact outcomes, not just counts.
    # Go and Zig embed local build paths. Their bytes are checked against
    # this job's pre-benchmark manifest instead of a different machine.
    grouped = defaultdict(list)
    for p in rows:
        grouped[p["suite"], p["target"], p["kind"]].append(p)
    result = []
    for (suite, target, kind), group in sorted(grouped.items()):
        counts = Counter(p["phase"] for p in group)
        h = hashlib.sha256()
        columns = ["case", "configuration", "phase", "diagnostic", "declared_features", "imports"]
        if suite not in {"wasip1", "zig"}:
            columns.append("sha256")
        for p in sorted(group, key=lambda row: row["case"]):
            h.update(json.dumps([p[k] for k in columns], separators=(",", ":")).encode() + b"\n")
        result.append(dict(suite=suite, target=target, kind=kind, inputs=len(group),
                           **{phase: counts[phase] for phase in PHASES}, fingerprint=h.hexdigest()))
    return result


def verify(suite, observed, *args, baseline=BASELINE):
    def selected(row):
        if suite == "tests":
            return row["suite"] in ("spec", "fuzz", "tinygo", "dwarf")
        if suite == "core":
            target, mode = args
            return (row["suite"] == suite and row["target"] == target
                    and (mode == "full" or row["kind"] == "test"))
        return row["suite"] == ("program" if suite == "programs" else suite)

    fields = ("suite", "target", "kind")
    with baseline.open() as handle:
        expected = index(filter(selected, csv.DictReader(handle)), *fields)
    with observed.open() as handle:
        actual = index(csv.DictReader(handle), *fields)
    changes = ["/".join(k) for k in sorted(expected.keys() | actual.keys()) if actual.get(k) != expected.get(k)]
    check(expected and not changes, f"probe inputs or blockers changed in {changes}. "
          "Compare probes.csv with the previous run before reviewing probe-baseline.csv.")


def main(suite, out, *args):
    out = Path(out).resolve()
    out.mkdir(parents=True, exist_ok=True)
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], text=True).strip()
    with tempfile.TemporaryDirectory() as tmp:
        rows = inspect_modules(suite, out, Path(tmp), *args)
    for p in rows:
        p["engine"], p["revision"] = "goengine", revision
        p["status"] = "PROBE_ONLY" if p["phase"] == "lower_ok" else "EXPECTED_REJECTION"
        p["dependencies"], p["target_milestone"] = review(p)
    fields = ("suite target case kind sha256 bytes phase diagnostic declared_features tables elements funcs "
              "engine configuration status dependencies target_milestone imports import_source public_check "
              "script command_index line revision").split()
    write_csv(out / "probes.csv", [{key: p[key] for key in fields} for p in rows])
    groups = inventory(rows)
    observed = out / "probe-observed.csv"
    write_csv(observed, groups)
    verify(suite, observed, *args)
    lines = [
        f"## GoEngine module probes · {suite}", "",
        "Independent inputs only. No instantiation, execution or script assertions. "
        "See probes.csv for SHA-256, configuration, imports, diagnostic and known dependencies.", "",
        "| Suite | Target | Kind | Inputs | Decode rejection | Validation rejection | Lowering rejection | Lowered |",
        "| --- | --- | --- | ---: | ---: | ---: | ---: | ---: |",
    ]
    for g in groups:
        lines.append("| " + " | ".join(str(g[k]) for k in g if k != "fingerprint") + " |")
    if suite in EXTERNAL | {"core"}:
        lines.extend(["", f"All {len(rows)} public CompileModule diagnostics matched the staged probe."])
    lines.extend(["", f"Tested commit: `{revision}`", ""])
    summary = "\n".join(lines)
    (out / "probe-summary.md").write_text(summary)
    if "GITHUB_STEP_SUMMARY" in os.environ:
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a") as handle:
            print(summary, file=handle)
    print(summary)


if __name__ == "__main__":
    main(*sys.argv[1:])
