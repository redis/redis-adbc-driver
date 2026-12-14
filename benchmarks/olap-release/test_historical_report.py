"""Historical comparisons expose drift without weakening result validation."""
import hashlib
import json
from pathlib import Path
import tempfile
import unittest

from historical_report import compare, SUITES
from test_selected_suite_audit import make_suite, BASELINE, CONTROL


class HistoricalReportTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory();self.addCleanup(self.temp.cleanup)
        self.previous = Path(self.temp.name)/'previous';self.current = Path(self.temp.name)/'current'
        for root, revision in ((self.previous, BASELINE), (self.current, CONTROL)):
            for suite in SUITES:
                make_suite(root, suite, revision)

    def test_fresh_host_and_file_drift_are_retained_alongside_all_queries(self):
        path = self.current/'ssb/environment.json';env = json.loads(path.read_text())
        env['host']['platform'] = 'new-kernel';path.write_text(json.dumps(env))
        (self.current/'ssb/sources.sha256').write_text('changed container bytes\n')
        markdown, result = compare(self.previous, self.current)
        self.assertEqual(len(result['queries']), 134*4)
        self.assertEqual(result['audits']['current']['validated_executions'], 2144)
        self.assertEqual(result['suites']['ssb']['queries_with_identical_reference_artifact'], 13)
        self.assertFalse(result['differences']['ssb']['source_file_manifests_identical'])
        self.assertEqual(result['differences']['ssb']['environment']['host']['current']['platform'], 'new-kernel')
        self.assertIn('not a same-host paired', markdown)

    def test_failed_validation_is_refused(self):
        path = self.current/'tpch/queries.jsonl'
        rows = [json.loads(x) for x in path.read_text().splitlines()]
        rows[0]['postgresql_validated_executions'] = 3
        path.write_text('\n'.join(json.dumps(x) for x in rows)+'\n')
        with self.assertRaisesRegex(ValueError, 'incomplete execution/validation'):
            compare(self.previous, self.current)

    def test_different_sql_is_refused_even_with_a_valid_updated_manifest(self):
        directory = self.current/'ssb';sql = 'SELECT 999;\n'
        path = directory/'queries/1.sql';path.write_text(sql)
        manifest = directory/'queries.sha256'
        lines = manifest.read_text().splitlines()
        lines[0] = hashlib.sha256(sql.encode()).hexdigest()+'  queries/1.sql'
        manifest.write_text('\n'.join(lines)+'\n')
        with self.assertRaisesRegex(ValueError, 'executed SQL differs'):
            compare(self.previous, self.current)


if __name__ == '__main__':
    unittest.main()
