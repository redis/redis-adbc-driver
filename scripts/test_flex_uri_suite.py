"""Exercise the Flex REDIS_URI suite checker (#841) on synthetic go test logs."""
import contextlib
import io
import json
from pathlib import Path
import tempfile
import unittest

import flex_uri_suite

PACKAGE = "github.com/adbc-drivers/redis/go"
KNOWN = """# comment
TestKnown a known bug (#1)
TestParent/known_sub a known subtest bug (#2)
"""


def events(*tests, package="fail", extra=()):
    """test2json events: each test is (name, outcome[, output lines])."""
    log = []
    for test in tests:
        name, outcome, *rest = test
        log.append({"Action": "run", "Package": PACKAGE, "Test": name})
        for line in (rest[0] if rest else []):
            log.append({"Action": "output", "Package": PACKAGE, "Test": name, "Output": line + "\n"})
        if outcome != "running":
            log.append({"Action": outcome, "Package": PACKAGE, "Test": name, "Elapsed": 0.5})
    for line in extra:
        log.append({"Action": "output", "Package": PACKAGE, "Output": line + "\n"})
    if package:
        log.append({"Action": package, "Package": PACKAGE, "Elapsed": 9.0})
    return "\n".join(json.dumps(e) for e in log) + "\n"


# Every listed test fails, as expected.
EXPECTED = [("TestOK", "pass"), ("TestKnown", "fail", ["    known_test.go:1: the known bug"]),
            ("TestParent", "fail"), ("TestParent/known_sub", "fail"), ("TestParent/other", "pass"),
            ("TestRefused", "skip")]


class FlexURISuiteCheck(unittest.TestCase):
    def check(self, log, *flags, known=KNOWN):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "run.json").write_text(log)
            (root / "known.txt").write_text(known)
            argv = ["check", str(root / "run.json"), "--known", str(root / "known.txt"),
                    "--summary", str(root / "summary.md"), "--results", str(root / "results.json"), *flags]
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                status = flex_uri_suite.main(argv)
            summary = (root / "summary.md").read_text()
            results = json.loads((root / "results.json").read_text())
            return status, summary, results, out.getvalue()

    def test_exactly_the_known_failures_pass(self):
        status, summary, results, _ = self.check(events(*EXPECTED))
        self.assertEqual(status, 0, summary)
        self.assertIn("Leaf failures: 2, of which known: 2", summary)
        self.assertEqual(results["unexpected"], [])
        # A parent that fails only through its known subtest is not a leaf.
        self.assertNotIn("Unexpected", summary)

    def test_an_unexpected_failure_fails_with_its_output_in_the_log(self):
        log = events(*EXPECTED, ("TestNew", "fail", ["    new_test.go:9: want 1, got 2"]))
        status, summary, results, stdout = self.check(log)
        self.assertEqual(status, 1)
        self.assertEqual(results["unexpected"], ["TestNew"])
        self.assertIn("`TestNew`", summary)
        self.assertIn("want 1, got 2", stdout)

    def test_an_unexpected_subtest_failure_fails(self):
        log = events(*[t for t in EXPECTED if t[0] != "TestParent/other"], ("TestParent/other", "fail"))
        status, _, results, _ = self.check(log)
        self.assertEqual(status, 1)
        self.assertEqual(results["unexpected"], ["TestParent/other"])

    def test_a_known_failure_that_passes_is_stale(self):
        log = events(*[("TestKnown", "pass") if t[0] == "TestKnown" else t for t in EXPECTED])
        status, summary, results, _ = self.check(log)
        self.assertEqual(status, 1)
        self.assertEqual(results["stale"], {"TestKnown": "pass"})
        self.assertIn("no longer fail", summary)

    def test_a_known_failure_that_skips_is_stale(self):
        log = events(*[("TestKnown", "skip") if t[0] == "TestKnown" else t for t in EXPECTED])
        status, _, results, _ = self.check(log)
        self.assertEqual(status, 1)
        self.assertEqual(results["stale"], {"TestKnown": "skip"})

    def test_a_known_failure_that_did_not_run(self):
        log = events(*[t for t in EXPECTED if t[0] != "TestKnown"])
        status, _, results, _ = self.check(log)
        self.assertEqual(status, 1)
        self.assertEqual(results["stale"], {"TestKnown": "not run"})
        # A selective run (-run or -skip) does not require every listed test.
        status, summary, _, _ = self.check(log, "--partial")
        self.assertEqual(status, 0, summary)

    def test_partial_still_reports_a_known_failure_that_passed(self):
        log = events(("TestKnown", "pass"), package="pass")
        status, _, results, _ = self.check(log, "--partial")
        self.assertEqual(status, 1)
        self.assertEqual(results["stale"], {"TestKnown": "pass"})

    def test_a_test_without_a_result_fails(self):
        status, summary, results, _ = self.check(events(*EXPECTED, ("TestHung", "running")))
        self.assertEqual(status, 1)
        self.assertEqual(results["unfinished"], ["TestHung"])
        self.assertIn("without a result", summary)

    def test_a_panic_fails_even_in_a_known_failure(self):
        log = events(*[("TestKnown", "fail", ["panic: runtime error: index out of range"])
                       if t[0] == "TestKnown" else t for t in EXPECTED])
        status, summary, results, _ = self.check(log)
        self.assertEqual(status, 1)
        self.assertTrue(results["panicked"])
        self.assertIn("## Panics", summary)

    def test_a_timeout_fails(self):
        log = events(*EXPECTED, extra=["panic: test timed out after 90m0s"])
        status, _, results, _ = self.check(log)
        self.assertEqual(status, 1)
        self.assertTrue(results["panicked"])

    def test_a_package_failure_without_a_failed_test_fails(self):
        status, summary, _, _ = self.check(events(("TestOK", "pass"), extra=["FAIL setup"]), known="")
        self.assertEqual(status, 1)
        self.assertIn("## Package output", summary)

    def test_a_log_without_a_package_result_fails(self):
        status, summary, _, _ = self.check(events(*EXPECTED, package=None))
        self.assertEqual(status, 1)
        self.assertIn("no result", summary)

    def test_results_keep_names_outcomes_and_timings_but_no_output(self):
        log = events(*EXPECTED, ("TestNew", "fail", ["    secret-looking output"]))
        _, _, results, _ = self.check(log)
        self.assertNotIn("secret-looking", json.dumps(results))
        self.assertIn({"test": "TestOK", "outcome": "pass", "elapsed": 0.5}, results["tests"])
        self.assertEqual(results["package"], "fail")

    def test_the_known_failures_file_is_strict(self):
        for bad in ["TestNoReason\n", "NotATest reason\n", "TestA one\nTestA two\n"]:
            with self.subTest(bad=bad), self.assertRaises(SystemExit):
                self.check(events(("TestOK", "pass"), package="pass"), known=bad)

    def test_the_repository_list_parses(self):
        path = Path(__file__).resolve().parent / "flex_uri_known_failures.txt"
        known = flex_uri_suite.read_known(path)
        self.assertTrue(known)
        self.assertTrue(all(reason for reason in known.values()))


if __name__ == "__main__":
    unittest.main()
