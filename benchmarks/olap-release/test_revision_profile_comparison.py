"""Synthetic revision-profile evidence checks; no Redis, EC2 or sockets."""
import hashlib
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

from ec2 import revision_profile_comparison as comparison

BASELINE = 'a' * 40
CHANGED = 'b' * 40


def digest(text):
    return hashlib.sha256(text.encode()).hexdigest()


def fixture(suite, query, mode):
    records = []
    scale = 1 if mode == 'baseline' else .5
    for amount in (1, 2, 9):
        record = {key: amount * scale for key in comparison.METRICS}
        record.update(allocated_bytes=amount * scale * 100,
                      client_user_cpu_seconds=amount * scale,
                      client_system_cpu_seconds=amount * scale * 2,
                      rows=4, typed_multiset_sha256=digest(suite + query),
                      ping_samples=100, ping_errors=0)
        records.append(record)
    return {
        'method': {'driver_source_commit': BASELINE if mode == 'baseline' else CHANGED,
                   'query_id': query, 'profile_test_sha256': digest('test source'),
                   'query_sha256': digest(suite + query + 'SQL'),
                   'hash_batch_reads': None, 'profile_repeats': 3,
                   'query_workers': 4, 'client_cpu_set': '4-7',
                   'client_memory_limit_bytes': 8 * 1024**3,
                   'memory_profile_rate': 4096, 'ping_probe_interval_ms': 10,
                   'allocator': 'Go Arrow; native comparison uses C Arrow'},
        'query_metrics': records,
        'profile_binary_sha256': digest(suite + mode),
        'server_cgroup': {'cpu_usage_seconds_delta': 30 * scale},
    }


class RevisionProfileComparisonTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.reset()

    def reset(self):
        for suite, query in comparison.PAIRS:
            for mode in comparison.MODES:
                self.write(suite, query, mode, fixture(suite, query, mode))

    def write(self, suite, query, mode, data):
        path = self.root / suite / f'q{query}-{mode}' / 'summary.json'
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(data))

    def compare(self):
        return comparison.compare(self.root, BASELINE, CHANGED)

    def test_complete_metrics_medians_and_reductions(self):
        markdown, rows = self.compare()
        self.assertEqual(len(rows), 4)
        row = rows[0]
        self.assertEqual(row['baseline']['allocated_bytes'], 200)
        self.assertEqual(row['changed']['allocated_bytes'], 100)
        self.assertEqual(row['baseline']['client_cpu_seconds'], 6)
        self.assertEqual(row['changed']['client_cpu_seconds'], 3)
        self.assertEqual(row['reduction_percent']['allocated_bytes'], 50)
        self.assertEqual(row['reduction_percent']['allocations'], 50)
        self.assertEqual(row['baseline']['server_cpu_seconds_all_three'], 30)
        self.assertEqual(row['baseline']['ping_samples'], 300)
        self.assertIn('different driver source binaries', markdown)
        self.assertIn('not primary native benchmark timings', markdown)
        self.assertIn('TPC-DS Q76', markdown)
        self.assertIn('50.00%', markdown)

    def test_method_or_provenance_mismatch_refused(self):
        changes = {'driver_source_commit': BASELINE, 'profile_test_sha256': digest('other test'),
                   'query_sha256': digest('other SQL'), 'query_id': '9', 'hash_batch_reads': 'false',
                   'profile_repeats': 2, 'query_workers': 8, 'client_cpu_set': '8-11',
                   'client_memory_limit_bytes': 1, 'memory_profile_rate': 8192,
                   'ping_probe_interval_ms': 20, 'allocator': 'other allocator'}
        for key, value in changes.items():
            with self.subTest(key=key):
                self.reset()
                data = fixture('tpch', '1', 'changed')
                data['method'][key] = value
                self.write('tpch', '1', 'changed', data)
                with self.assertRaises(ValueError):
                    self.compare()

    def test_all_six_results_must_match(self):
        for mode in comparison.MODES:
            for index in range(3):
                for key, value in [('rows', 5), ('typed_multiset_sha256', digest('wrong'))]:
                    with self.subTest(mode=mode, index=index, key=key):
                        self.reset()
                        data = fixture('tpcds', '76', mode)
                        data['query_metrics'][index][key] = value
                        self.write('tpcds', '76', mode, data)
                        with self.assertRaises(ValueError):
                            self.compare()

    def test_missing_or_extra_repetitions_refused(self):
        for size in (0, 2, 4):
            with self.subTest(size=size):
                self.reset()
                data = fixture('tpch', '9', 'changed')
                data['query_metrics'] = (data['query_metrics'] * 2)[:size]
                self.write('tpch', '9', 'changed', data)
                with self.assertRaises(ValueError):
                    self.compare()

    def test_binary_must_be_fixed_for_each_revision_within_suite(self):
        for mode in comparison.MODES:
            with self.subTest(mode=mode):
                self.reset()
                data = fixture('tpch', '9', mode)
                data['profile_binary_sha256'] = digest('rebuilt binary')
                self.write('tpch', '9', mode, data)
                with self.assertRaisesRegex(ValueError, 'binary changed'):
                    self.compare()

    def test_invalid_metric_or_identity_refused(self):
        for value in (float('nan'), float('inf'), -1, '10', True):
            with self.subTest(value=value):
                self.reset()
                data = fixture('tpch', '1', 'baseline')
                data['query_metrics'][0]['allocated_bytes'] = value
                self.write('tpch', '1', 'baseline', data)
                with self.assertRaises(ValueError):
                    self.compare()
        for bad in ('main', '/tmp/private', 'c' * 39, 'C' * 40):
            with self.subTest(revision=bad):
                with self.assertRaises(ValueError):
                    comparison.compare(self.root, bad, CHANGED)
        with self.assertRaises(ValueError):
            comparison.compare(self.root, BASELINE, BASELINE)

    def test_zero_denominator_and_unknown_private_fields(self):
        for mode in comparison.MODES:
            data = fixture('tpch', '1', mode)
            for record in data['query_metrics']:
                record['gcs'] = 0
                record['endpoint'] = 'redis://secret.invalid:1234'
            data['method']['infrastructure_id'] = 'private-marker'
            data['server_cgroup']['path'] = '/tmp/private-marker'
            self.write('tpch', '1', mode, data)
        markdown, rows = self.compare()
        self.assertIsNone(rows[0]['reduction_percent']['gcs'])
        serialized = markdown + json.dumps(rows, allow_nan=False)
        for private in ('private-marker', 'secret.invalid', '/tmp/'):
            self.assertNotIn(private, serialized)

    def test_cli_writes_reports_and_optimized_python_still_validates(self):
        command = [sys.executable, '-O', str(Path(comparison.__file__)), str(self.root),
                   '--baseline-revision', BASELINE, '--changed-revision', CHANGED]
        subprocess.run(command, check=True, capture_output=True, text=True)
        self.assertEqual(len(json.loads((self.root / 'revision-comparison.json').read_text())), 4)
        self.assertTrue((self.root / 'REVISION_COMPARISON.md').exists())
        (self.root / 'revision-comparison.json').unlink()
        (self.root / 'REVISION_COMPARISON.md').unlink()
        data = fixture('tpch', '1', 'changed')
        data['method']['hash_batch_reads'] = 'true'
        self.write('tpch', '1', 'changed', data)
        result = subprocess.run(command, capture_output=True, text=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertFalse((self.root / 'revision-comparison.json').exists())
        self.assertFalse((self.root / 'REVISION_COMPARISON.md').exists())


if __name__ == '__main__':
    unittest.main()
