"""Bind synthetic revision profiles to native query/source evidence offline."""
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

import audit_ec2_results as audit
from ec2 import revision_profile_comparison as comparison
from test_revision_profile_comparison import BASELINE, CHANGED, fixture


class RevisionProfileAuditTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.directory = Path(self.temp.name)
        self.roots = [self.directory / 'baseline', self.directory / 'changed']
        self.profiles = self.directory / 'profiles'
        self.reset()

    def write_json(self, path, data):
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(data))

    def reset(self):
        for root, mode, revision in zip(self.roots, comparison.MODES, (BASELINE, CHANGED)):
            for suite in audit.SUITES:
                self.write_json(root / suite / 'environment.json', {'driver_source_commit': revision})
            for suite, query in comparison.PAIRS:
                path = root / suite / 'queries' / f'{query}.sql'
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text(suite + query + 'SQL')
                self.write_json(self.profiles / suite / f'q{query}-{mode}' / 'summary.json',
                                fixture(suite, query, mode))
            for suite in ('tpch', 'tpcds'):
                records = [{'query': query, 'rows': 4}
                           for item_suite, query in comparison.PAIRS if item_suite == suite]
                (root / suite / 'queries.jsonl').write_text('\n'.join(json.dumps(row) for row in records) + '\n')

    def check(self):
        return audit.revision_profile_controls(self.roots, self.profiles)

    def test_complete_revision_evidence_has_24_validated_profiles(self):
        result = self.check()
        self.assertEqual(result['queries'], 4)
        self.assertEqual(result['profile_executions'], 24)
        self.assertEqual(result['validated_profile_executions'], 24)
        self.assertTrue(result['matching_typed_multisets_per_query'])
        self.assertTrue(result['native_query_hash_and_row_count_checks'])
        self.assertEqual(result['driver_source_commits'], {'baseline': BASELINE, 'changed': CHANGED})
        self.assertEqual(len(result['compiled_binary_sha256']), 4)
        self.assertEqual(audit.revision_profile_controls(self.roots + [self.directory / 'unused'], self.profiles), result)

    def test_native_pins_must_be_consistent_across_all_three_suites(self):
        for root in self.roots:
            for suite in audit.SUITES:
                with self.subTest(root=root.name, suite=suite):
                    self.reset()
                    self.write_json(root / suite / 'environment.json', {'driver_source_commit': 'c' * 40})
                    with self.assertRaisesRegex(ValueError, 'pins differ across suites'):
                        self.check()

    def test_consistent_native_pin_still_must_match_profile_pin(self):
        for root in self.roots:
            with self.subTest(root=root.name):
                self.reset()
                for suite in audit.SUITES:
                    self.write_json(root / suite / 'environment.json', {'driver_source_commit': 'c' * 40})
                with self.assertRaisesRegex(ValueError, 'driver source pin differs'):
                    self.check()

    def test_profile_pin_mismatch_refused(self):
        path = self.profiles / 'tpch' / 'q1-changed' / 'summary.json'
        data = json.loads(path.read_text())
        data['method']['driver_source_commit'] = BASELINE
        self.write_json(path, data)
        with self.assertRaisesRegex(ValueError, 'driver source pin differs'):
            self.check()

    def test_native_query_bytes_must_match_profiles_for_each_mode(self):
        for root in self.roots:
            for suite, query in comparison.PAIRS:
                with self.subTest(root=root.name, suite=suite, query=query):
                    self.reset()
                    (root / suite / 'queries' / f'{query}.sql').write_text('different SQL bytes')
                    with self.assertRaisesRegex(ValueError, 'native/profile query hash differs'):
                        self.check()

    def test_native_row_count_must_match_profiles_for_each_mode(self):
        for root in self.roots:
            with self.subTest(root=root.name):
                self.reset()
                path = root / 'tpcds' / 'queries.jsonl'
                records = [json.loads(line) for line in path.read_text().splitlines()]
                records[1]['rows'] = 5
                path.write_text('\n'.join(json.dumps(row) for row in records))
                with self.assertRaisesRegex(ValueError, 'native/profile row count differs'):
                    self.check()

    def test_missing_or_duplicate_native_query_record_refused(self):
        for duplicate in (False, True):
            with self.subTest(duplicate=duplicate):
                self.reset()
                path = self.roots[0] / 'tpch' / 'queries.jsonl'
                records = [json.loads(line) for line in path.read_text().splitlines()]
                records = records + [records[0]] if duplicate else records[1:]
                path.write_text('\n'.join(json.dumps(row) for row in records))
                with self.assertRaisesRegex(ValueError, 'expected one native query record'):
                    self.check()
        with self.assertRaisesRegex(ValueError, 'require baseline and changed'):
            audit.revision_profile_controls(self.roots[:1], self.profiles)

    def test_legacy_and_revision_profile_cli_flags_mutually_exclusive(self):
        result = subprocess.run([sys.executable, audit.__file__, 'baseline', 'changed',
                                 '--output', str(self.directory / 'audit.json'),
                                 '--profiles', 'legacy', '--revision-profiles', 'revisions'],
                                capture_output=True, text=True)
        self.assertEqual(result.returncode, 2)
        self.assertIn('not allowed with argument', result.stderr)
        self.assertFalse((self.directory / 'audit.json').exists())


if __name__ == '__main__':
    unittest.main()
