import json
from pathlib import Path
import subprocess
import sys
import unittest

from ci_test_matrix import select_cluster_api_matrix, select_matrix


ROOT = Path(__file__).resolve().parents[1]


class MatrixTests(unittest.TestCase):
    def test_pull_requests_run_arm64_only(self):
        rows = select_matrix("pull_request")["include"]
        self.assertEqual(
            [(r["arch"], r["runner"], r["environment"]) for r in rows],
            [("arm64", "ubuntu-24.04-arm", "software-cluster")],
        )
        self.assertEqual([r["environment"] for r in rows if r["integrations"]],
                         ["software-cluster"])

    def test_non_pr_events_run_both_architectures(self):
        for event in ("schedule", "release", "workflow_dispatch"):
            with self.subTest(event=event):
                rows = select_matrix(event)["include"]
                self.assertEqual(
                    [(r["arch"], r["runner"], r["environment"]) for r in rows],
                    [("amd64", "ubuntu-24.04", "software-cluster"),
                     ("arm64", "ubuntu-24.04-arm", "software-cluster")],
                )
                self.assertTrue(all(r["integrations"] for r in rows))

    def test_cluster_api_suite_runs_both_architectures_except_on_pull_requests(self):
        self.assertEqual(select_cluster_api_matrix("pull_request"), {"include": []})
        for event in ("schedule", "release", "workflow_dispatch"):
            with self.subTest(event=event):
                rows = select_cluster_api_matrix(event)["include"]
                self.assertEqual(
                    [(r["arch"], r["runner"], r["environment"], r["integrations"]) for r in rows],
                    [("amd64", "ubuntu-24.04", "software-oss-cluster", False),
                     ("arm64", "ubuntu-24.04-arm", "software-oss-cluster", False)],
                )
        # Its gate's artifact pattern can't collect the proxy fixture's reports.
        self.assertFalse(any(r["environment"].startswith("software-oss-cluster")
                             for e in ("pull_request", "schedule") for r in select_matrix(e)["include"]))

    def test_cli_selects_by_event(self):
        script = Path(__file__).with_name("ci_test_matrix.py")
        for event, arches in (("pull_request", ["arm64"]), ("schedule", ["amd64", "arm64"])):
            with self.subTest(event=event):
                output = subprocess.check_output([sys.executable, str(script), "--event", event])
                self.assertEqual([r["arch"] for r in json.loads(output)["include"]], arches)
        for event, arches in (("pull_request", []), ("release", ["amd64", "arm64"])):
            with self.subTest(event=event, cluster_api=True):
                output = subprocess.check_output([sys.executable, str(script), "--event", event, "--cluster-api"])
                self.assertEqual([r["arch"] for r in json.loads(output)["include"]], arches)
        missing = subprocess.run([sys.executable, str(script)], capture_output=True)
        self.assertNotEqual(missing.returncode, 0)
        self.assertEqual(missing.stdout, b"")

    def test_nightly_test_run_keeps_both_architectures(self):
        workflow = (ROOT / ".github/workflows/test.yml").read_text()
        self.assertRegex(workflow, r"(?m)^  schedule:\n    - cron: ")
        self.assertIn('python3 scripts/ci_test_matrix.py --event "$EVENT"', workflow)


if __name__ == "__main__":
    unittest.main()
