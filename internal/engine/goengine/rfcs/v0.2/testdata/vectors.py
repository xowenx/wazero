"""Standalone Wasm input construction for the RFC. No engine or cache code."""

from pathlib import Path

ROOT = Path(__file__).resolve().parent / "fixtures"


def hx(s):
    return bytes.fromhex(s)


def u(n):
    """Unsigned LEB128 for small, non-negative Wasm immediates."""
    return bytes([n]) if n < 128 else bytes([128 + (n & 127)]) + u(n >> 7)


def buf(b):
    return u(len(b)) + b


def sec(i, b):
    return u(i) + buf(b)


def module(types, sig, ops):
    """A single exported run function, without import or start sections."""
    b = hx("00 61 73 6d 01 00 00 00")
    b += sec(1, u(len(types)) + b"".join(map(hx, types)))
    b += sec(3, u(1) + u(sig))
    b += sec(7, u(1) + buf(b"run") + hx("00 00"))
    return b + sec(10, u(1) + buf(hx("00 " + ops + " 0b")))


def save(name, b):
    path = ROOT / (name + ".wasm")
    path.parent.mkdir(exist_ok=True)
    path.write_bytes(b)


def change(name, source, old, new):
    b = (ROOT / (source + ".wasm")).read_bytes()
    x, y = hx(old), hx(new)
    if len(x) != len(y) or b.count(x) != 1:
        raise ValueError(f"expected a unique fixed-size replacement for {name}")
    save(name, b.replace(x, y))


struct = "5f 01 7f 00"
signature = "60 00 01 7f"
ops = "41 2a fb 00 00 fb 02 01 00"
save("equiv", module([struct, struct, signature], 2, ops))
# 64 in s33 must be encoded c0 00. The struct.new/get operands are u32.
save(
    "index64",
    module(["60 00 00"] * 64 + [struct, signature], 65, "d0 c0 00 d1 41 29 fb 00 40 fb 02 40 00 6a"),
)
save("invalid/layout-mismatch", module([struct, "5f 01 7f 01", signature], 2, ops))
save("invalid/missing-type", module([struct, signature], 1, "41 2a fb 00 02 fb 02 00 00"))
save("invalid/function-as-struct", module([struct, signature], 1, "41 2a fb 00 01 fb 02 00 00"))
save("invalid/bad-field", module([struct, signature], 1, "41 2a fb 00 00 fb 02 00 01"))
save("invalid/wrong-initializer", module([struct, signature], 1, "42 2a fb 00 00 fb 02 00 00"))
save("invalid/truncated-subopcode", module([struct, signature], 1, "41 2a fb 80 80 80 80 80"))
save(
    "invalid/truncated-field", module([struct, signature], 1, "41 2a fb 00 00 fb 02 00 80 80 80 80 80")
)
save("invalid/truncated-binary", (ROOT / "A.wasm").read_bytes()[:-1])
change("invalid/bad-mutable-bit", "A", "5f 01 7f 00", "5f 01 7f 02")
change("invalid/struct-as-func", "A", "03 04 03 02 03 04", "03 04 03 00 03 04")
change("invalid/immutable-set", "cell", "5f 01 7f 01", "5f 01 7f 00")
change("invalid/nullable-argument", "A", "60 01 63 00 01 7f", "60 01 64 00 01 7f")
change("invalid/wrong-null-kind", "cell", "d0 00 0b", "d0 01 0b")
# Syntactically valid inputs explicitly outside v0.2.
save("unsupported/export-ref", module([struct, "60 00 01 63 00"], 1, "41 2a fb 00 00"))
save("unsupported/array", module(["5e 7f 01", signature], 1, "41 2a fb 08 00 01 fb 0f"))
save("unsupported/dead-i31", module([signature], 0, "00 41 2a fb 1c fb 1e"))
save("unsupported/self-ref", module(["5f 01 63 00 01", signature], 1, "41 2a"))
save("unsupported/packed", module(["5f 01 78 00", signature], 1, "41 2a fb 00 00 fb 04 00 00"))
save("unsupported/sub", module(["50 00 " + struct, signature], 1, "41 2a fb 00 00 fb 02 00 00"))
save(
    "unsupported/import-ref",
    hx("00 61 73 6d 01 00 00 00")
    + sec(1, hx("02 " + struct + " 60 01 63 00 00"))
    + sec(2, hx("01") + buf(b"env") + buf(b"accept") + hx("00 01")),
)
save(
    "unsupported/global-ref",
    hx("00 61 73 6d 01 00 00 00")
    + sec(1, hx("01 " + struct))
    + sec(6, hx("01 63 00 01 d0 00 0b"))
    + sec(7, hx("01") + buf(b"ref") + hx("03 00")),
)

# Binary equivalents of selected directives of WebAssembly/spec struct.wast.
# Keep their provenance and inventory separate from the bespoke 31 inputs.
(ROOT.parent / "official").mkdir(exist_ok=True)


def origin(n, b):
    (ROOT.parent / "official" / f"{n}.wasm").write_bytes(hx("00 61 73 6d 01 00 00 00") + b)


for mut, line in [(0, 36), (1, 40)]:
    origin("invalid-" + str(line), sec(1, hx("01 5f 01 64 01") + u(mut)))
origin(
    "invalid-58",
    sec(1, hx("03 5f 01 7e 00 5f 01 7f 00 60 01 64 00 01 7f"))
    + sec(3, hx("01 02"))
    + sec(10, u(1) + buf(hx("00 20 00 fb 02 00 00 0b"))),
)


def export(name, i):
    return buf(name.encode()) + u(0) + u(i)


origin(
    "invalid-132",
    sec(1, hx("02 5f 01 7e 00 60 01 64 00 00"))
    + sec(3, hx("01 01"))
    + sec(7, u(1) + export("struct.set-immutable", 0))
    + sec(10, u(1) + buf(hx("00 20 00 42 01 fb 05 00 00 0b"))),
)
origin(
    "nulls",
    sec(1, hx("02 5f 02 7f 00 7f 01 60 00 00"))
    + sec(3, hx("02 01 01"))
    + sec(7, u(2) + export("struct.get-null", 0) + export("struct.set-null", 1))
    + sec(
        10,
        u(2)
        + buf(hx("01 01 63 00 20 00 fb 02 00 01 1a 0b"))
        + buf(hx("01 01 63 00 20 00 41 00 fb 05 00 01 0b")),
    ),
)
