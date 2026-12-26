"""Compare stable result identities with a reviewed, per-package inventory.

Raw names and diagnostics stay in the artifact. Print a candidate inventory for
review with "python3 inventory.py tests DIR/tests.csv" (or a benchmark suite
and its benchmarks.csv). CI never updates the checked-in inventory.
"""
import csv
import hashlib
from collections import defaultdict
from pathlib import Path
import re
import sys


EXPECTED = Path(__file__).with_name("inventory.tsv")
MODULE = "github.com/tetratelabs/wazero"


def identity(suite, row):
    if suite == "tests":
        package = row["package"]
        name = row["test"]
        # api/wasm_test.go formats a test-local, non-nil pointer in hex.
        if package == MODULE + "/api" and re.fullmatch(r"TestEncodeDecodeExternRef/[1-9a-f][0-9a-f]*", name):
            name = "TestEncodeDecodeExternRef/<nonzero>"
    else:
        package, name = "-", row["benchmark"]
    status = row["status"]
    if status not in ("pass", "skip"):
        raise ValueError(f"{suite} {package} {name}: {status}")
    detail = ""
    if status == "skip":
        detail = re.sub(r"^\S+\.go:\d+:\s*", "", row["detail"])
    return package, name, status, detail


def inventory(suite, rows):
    groups = defaultdict(dict)
    for row in rows:
        package, name, status, detail = identity(suite, row)
        if name in groups[package]:
            raise ValueError(f"duplicate {suite} result: {package} {name}")
        groups[package][name] = (status, detail)
    if not groups:
        raise ValueError(f"empty {suite} inventory")
    records = {}
    for package, tests in sorted(groups.items()):
        h = hashlib.sha256()
        skipped = 0
        for name, (status, detail) in sorted(tests.items()):
            skipped += status == "skip"
            h.update(f"{name}\0{status}\0{detail}\n".encode())
        records[package] = (str(len(tests)), str(skipped), h.hexdigest())
    return records


def verify(suite, path):
    with path.open(newline="") as handle:
        verify_rows(suite, csv.DictReader(handle))


def verify_rows(suite, rows, expected=EXPECTED):
    reference = {}
    with expected.open() as handle:
        for group, package, count, skips, digest in csv.reader(handle, delimiter="\t"):
            if group == suite:
                if package in reference:
                    raise ValueError(f"duplicate inventory for {group} {package}")
                reference[package] = (count, skips, digest)
    actual = inventory(suite, rows)
    changed = [name for name in sorted(actual.keys() | reference.keys())
               if actual.get(name) != reference.get(name)]
    if changed:
        raise ValueError(f"{suite} result identities, skips or diagnostics changed in "
                         f"{', '.join(changed)}. Compare the artifact with the last successful run "
                         "before updating inventory.tsv.")


if __name__ == "__main__":
    group, results = sys.argv[1:]
    with open(results, newline="") as handle:
        for pkg, values in inventory(group, csv.DictReader(handle)).items():
            print(group, pkg, *values, sep="\t")
