"""Evidence audit must reject incomplete, incorrect, or misconfigured trials."""
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

HERE = Path(__file__).resolve().parent


class LatestEvidenceAudit(unittest.TestCase):
    def rejected(self, mutate):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary) / 'results'
            shutil.copytree(HERE / 'results/2026-12-15-latest', root)
            path = root / 'redis.json'
            journal = json.loads(path.read_text())
            mutate(journal)
            path.write_text(json.dumps(journal))
            result = subprocess.run([sys.executable, str(HERE / 'latest_report.py'), str(root)],
                                    capture_output=True, text=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('AssertionError', result.stderr)

    def test_reject_unvalidated_row(self):
        self.rejected(lambda j: j['trials'][0].update(validated=False))

    def test_reject_missing_trial(self):
        self.rejected(lambda j: j['trials'].pop())

    def test_reject_wrong_trial_qpf(self):
        self.rejected(lambda j: j['trials'][0]['preflight'].update(
            query_performance_factor={'active': True, 'scaling_factor': 1}))


if __name__ == '__main__':
    unittest.main()
