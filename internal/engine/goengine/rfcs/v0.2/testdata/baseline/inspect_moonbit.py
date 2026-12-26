"""Compare selected printed operators from the v0.1 CI modules. Run against programs.sh output."""

import csv
import hashlib
import re
import subprocess
import sys
from pathlib import Path

here = Path(__file__).resolve().parent
folder = Path(sys.argv[1])
fingerprints = {
    name: sha for sha, name in [ln.split() for ln in (here / "modules.sha256").read_text().splitlines()]
}
keys = [
    "struct.new",
    "struct.get",
    "struct.set",
    "array.new_fixed",
    "array.new_data",
    "array.new_default",
    "array.get",
    "array.set",
    "call_ref",
    "call_indirect",
    "ref.as_non_null",
    "ref.i31",
    "i31.get_s",
    "i31.get_u",
    "br_on_cast",
    "br_on_cast_fail",
    "rec",
    "sub",
    "table",
    "data",
    "import",
]
targets = sorted((folder / "wasm-gc").glob("*.wasm"))
if {"wasm-gc/" + p.name for p in targets} != {k for k in fingerprints if k.startswith("wasm-gc/")}:
    raise ValueError("missing or unexpected wasm-gc program")
out = csv.writer(sys.stdout, lineterminator="\n")
out.writerow(["module", "bytes"] + keys + ["has_f64", "has_f32"])
for path in targets:
    b = path.read_bytes()
    if hashlib.sha256(b).hexdigest() != fingerprints["wasm-gc/" + path.name]:
        raise ValueError(f"different input {path}")
    wat = subprocess.check_output(
        ["moon-wasm-opt", str(path), "--all-features", "--print", "-o", "/dev/null"], text=True
    )
    tokens = re.findall(r"\(([a-zA-Z0-9_.]+)(?=[\s)])", wat)
    out.writerow(
        [path.name, len(b)]
        + [tokens.count(k) for k in keys]
        + [int(bool(re.search(r"\b" + ty + r"\b", wat))) for ty in ("f64", "f32")]
    )
