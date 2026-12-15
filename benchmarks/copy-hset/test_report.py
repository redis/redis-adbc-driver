import copy
import json
from pathlib import Path
import unittest

import report


class ReportAuditTest(unittest.TestCase):
    def setUp(self):
        self.value = json.loads((Path(__file__).parent / 'results/2026-12-14/redis/baseline.json').read_text())

    def test_real_complete_campaign(self):
        self.assertIs(report.audit(self.value, 'redis'), self.value)
        self.assertEqual(len(self.value['trials']), 64)

    def test_missing_trial_rejected(self):
        self.value['trials'].pop()
        with self.assertRaisesRegex(AssertionError, 'missing'):
            report.audit(self.value, 'redis')

    def test_duplicate_trial_rejected(self):
        self.value['trials'].append(copy.deepcopy(self.value['trials'][0]))
        with self.assertRaisesRegex(AssertionError, 'duplicate'):
            report.audit(self.value, 'redis')

    def test_incomplete_campaign_rejected(self):
        self.value['complete'] = False
        with self.assertRaisesRegex(AssertionError, 'incomplete'):
            report.audit(self.value, 'redis')

    def test_invalid_timing_rejected(self):
        self.value['trials'][0]['ack_seconds'] = self.value['trials'][0]['ready_seconds'] + 1
        with self.assertRaises(AssertionError):
            report.audit(self.value, 'redis')

    def test_wrong_fixture_rejected(self):
        other = copy.deepcopy(self.value)
        other['fixture_sha256'] = 'different'
        with self.assertRaisesRegex(AssertionError, 'different fixtures'):
            report.fixture_hash([self.value, other])

    def test_unvalidated_trial_rejected(self):
        self.value['trials'][0]['validated'] = False
        with self.assertRaises(AssertionError):
            report.audit(self.value, 'redis')


if __name__ == '__main__':
    unittest.main()
