"""Reduce only the entrypoint inputs in a copy of the pinned MoonBit programs."""

import sys
from pathlib import Path


def replace(program, before, after, count=1):
    path = Path(sys.argv[1]) / program / f"{program}.mbt"
    body, marker, entry = path.read_text().partition("pub fn run() -> Unit {")
    if not marker or entry.count(before) != count:
        raise ValueError(f"review upstream {program} entrypoint before changing its smoke inputs")
    path.write_text(body + marker + entry.replace(before, after))


# fib(0) = fib(1) = 1. Both Tak variants return 7 per repetition.
replace("fib", "fib(40) == 165580141", "fib(20) == 10946")
replace("loop", "i <= 1000000000", "i <= 100000")
replace("fft", "i <= 16", "i <= 6")
replace("quicksort", ", 500000)", ", 8192)", count=2)
for program in ("takc", "taku"):
    replace(program, "repeat(2000, 0) == 14000", "repeat(2, 0) == 14")
# soli already solves just one board. Keep the original search and assertion.
