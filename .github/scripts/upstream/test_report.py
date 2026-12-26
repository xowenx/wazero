"""Exercise drift checks with small, deliberately inconsistent reports."""
import csv
from pathlib import Path
import tempfile
import unittest

import inventory
import report


class TestResultInventory(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.out = Path(tmp.name)
        self.expected = self.out / "expected.tsv"
        self.rows = [
            dict(package="example", test="TestEngine", status="pass", detail=""),
            dict(package="example", test="TestEngine/call", status="pass", detail=""),
            dict(package="example", test="TestEngine/blocked", status="skip", detail="e.go:7: unsupported i31"),
        ]
        record = inventory.inventory("tests", self.rows)["example"]
        with self.expected.open("w", newline="") as f:
            csv.writer(f, delimiter="\t").writerow(["tests", "example", *record])

    def verify(self, rows):
        inventory.verify_rows("tests", rows, self.expected)

    def test_order_and_source_line_are_incidental(self):
        self.rows[-1]["detail"] = "e.go:101: unsupported i31"
        self.verify(reversed(self.rows))

    def test_result_drift(self):
        for rows in [
            self.rows[:2],
            self.rows + self.rows[:1],
            [*self.rows[:2], dict(self.rows[-1], detail="e.go:7: unsupported f32")],
            [self.rows[0], dict(self.rows[1], status="skip"), self.rows[2]],
            [self.rows[0], dict(self.rows[1], test="TestEngine/something_else"), self.rows[2]],
            [dict(self.rows[0], status="fail"), *self.rows[1:]],
        ]:
            with self.subTest(rows=rows), self.assertRaises(ValueError):
                self.verify(rows)

    def test_address_normalization_is_scoped(self):
        a = dict(self.rows[0], package=inventory.MODULE + "/api", test="TestEncodeDecodeExternRef/aff1")
        b = dict(a, test="TestEncodeDecodeExternRef/b001")
        self.assertEqual(inventory.identity("tests", a), inventory.identity("tests", b))
        self.assertNotEqual(inventory.identity("tests", a), inventory.identity("tests", dict(a, test="TestEncodeDecodeExternRef/0")))
        self.assertNotEqual(inventory.identity("tests", dict(a, package="elsewhere")),
                            inventory.identity("tests", dict(b, package="elsewhere")))

    def test_duplicate_v8_compile(self):
        (self.out / "node.log").write_text("wasm fib.wasm COMPILED\n" * 2)
        with self.assertRaisesRegex(ValueError, "duplicate V8 compile"):
            report.reference(self.out, smoke=True)

    def test_core_cannot_lose_an_upstream_case(self):
        (self.out / "drivers.tsv").write_text("kind\ntest\n")
        (self.out / "test.log").write_text("Total tests: 10285, passed: 10270, failed: 0, skipped: 15.\n")
        with self.assertRaisesRegex(ValueError, "review MoonBit"):
            report.moonbit(self.out, "wasm", "fast")
