"""Regression tests for the probe inventory gates. No compiler or CI files required."""

import tempfile
import unittest
from pathlib import Path

import probe


class ProbeChecks(unittest.TestCase):
    def setUp(self):
        self.driver = dict(suite="core", target="wasm", kind="test", case="a.wasm",
                           configuration="v2", sha256="a" * 64, phase="lower",
                           diagnostic="goengine: unsupported table or element segment",
                           declared_features="f64|table", public_check="matched_rejection",
                           imports=[dict(module="exception", name="throw", kind="function")])

    def test_manifest_match(self):
        src = probe.index([self.driver], *probe.KEY)
        probe.verify_inputs(src, [self.driver.copy()])
        for reason, rows in (
            ("duplicate", [self.driver, self.driver]),
            ("wrong probe rows", []),
            ("wrong probe rows", [dict(self.driver, kind="bench")]),
            ("wrong bytes", [dict(self.driver, sha256="b" * 64)]),
            ("imports differ", [dict(self.driver, imports=[])]),
            ("missing public API check", [dict(self.driver, public_check="not_requested")]),
        ):
            with self.subTest(reason=reason), self.assertRaisesRegex(ValueError, reason):
                probe.verify_inputs(src, rows)

    def test_core_modes_and_exact_blockers(self):
        # Keep counts fixed while changing the blocked input or diagnostic.
        test = dict(self.driver, imports="[]")
        bench = dict(test, kind="bench")
        with tempfile.TemporaryDirectory() as tmp:
            golden, actual = Path(tmp, "golden.csv"), Path(tmp, "actual.csv")
            probe.write_csv(golden, probe.inventory([test, bench]))
            probe.write_csv(actual, probe.inventory([test]))
            probe.verify("core", actual, "wasm", "fast", baseline=golden)
            with self.assertRaisesRegex(ValueError, "core/wasm/bench"):
                probe.verify("core", actual, "wasm", "full", baseline=golden)
            probe.verify("core", golden, "wasm", "full", baseline=golden)
            for change in (dict(diagnostic="different"), dict(case="b.wasm"), dict(sha256="b" * 64),
                           dict(phase="lower_ok", diagnostic=""), dict(declared_features="table")):
                probe.write_csv(actual, probe.inventory([dict(test, **change), bench]))
                with self.subTest(change=change), self.assertRaisesRegex(ValueError, "core/wasm/test"):
                    probe.verify("core", actual, "wasm", "full", baseline=golden)

    def test_lowering_does_not_clear_remaining_dependencies(self):
        self.assertEqual(("float|moonrun-host|table", "v0.5"), probe.review(self.driver))
        listener = dict(suite="fuzz", target="v2", case="2078.wasm", phase="lower_ok",
                        diagnostic="", declared_features="")
        self.assertEqual(("function-listeners", "v0.5"), probe.review(listener))
