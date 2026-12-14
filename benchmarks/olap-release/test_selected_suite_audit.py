"""Selected native-suite controls are complete within their declared scope."""
import hashlib
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

import audit_ec2_results
import audit_selected_suites
import paired_report

BASELINE = 'a' * 40
CONTROL = 'b' * 40
ENGINES = ('redis', 'duckdb', 'postgresql', 'clickhouse')


def digest(value):
    return hashlib.sha256(value.encode()).hexdigest()


def write_json(path, value):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(value))


def make_suite(root, suite, revision):
    directory = root / suite
    directory.mkdir(parents=True, exist_ok=True)
    write_json(directory / 'environment.json', {
        'driver_source_commit': revision, 'host': {'cpus': 8}, 'servers': {'redis': 'Software'},
        'source_tables': {'rows': 100}, 'packages': {'python': 'same'},
        'harness_file_sha256': {'run.py': digest('run harness')},
    })
    measurement_keys = ('client_cpus', 'client_threads', 'client_memory_limit_bytes', 'worker_memory_limit_bytes',
                        'worker_memory_isolation', 'duckdb_memory_limit', 'route', 'table_mode',
                        'statement_timeout_seconds', 'numeric_tolerance', 'ordering_validation', 'reference_corrections')
    metadata = {key: None for key in measurement_keys}
    metadata.update(scale_factor=.1, warmups=1, repeats=3, driver_library={'sha256': digest(revision)})
    write_json(directory / 'metadata.json', metadata)
    proof = {'distribution': 'Redis Software', 'mode': 'RAM', 'status': 'active',
             'qpf': {'active': True, 'scaling_factor': 4}, 'search_workers': 6,
             'sched_policy': 'mnp', 'conns': 32, 'active_primary_shards': 1,
             'resp_version': 3, 'tls_certificate_verification': True}
    for filename in ('redis-preflight.json', 'redis-postflight.json'):
        write_json(directory / filename, proof)
    (directory / 'sources.sha256').write_text(digest('same loaded fixture') + '  data.tbl\n')
    records = []
    manifest = []
    for query in range(1, paired_report.SUITES[suite] + 1):
        sql = f'SELECT {query};\n'
        path = directory / 'queries' / f'{query}.sql'
        path.parent.mkdir(exist_ok=True)
        path.write_text(sql)
        manifest.append(digest(sql) + f'  queries/{query}.sql')
        record = {'query': str(query), 'rows': 1,
                  'redis_warmup_execution_diagnostics': {
                      'process_allocated_bytes_during_execute': 100, 'redis_commands': 2,
                      'connection_read_bytes': 200, 'connection_written_bytes': 30,
                      'aggregate_metrics': {'returned_tuples': 1, 'represented_rows': 100},
                  }}
        for engine in ENGINES:
            record.update({engine + '_status': 'ok', engine + '_validated_executions': 4,
                           engine + '_seconds': [1., 1.1, 1.2], engine + '_median_seconds': 1.1,
                           engine + '_warmup_seconds': 1.5,
                           engine + '_result_artifacts': {str(i): {'bytes': 10, 'sha256': digest('result')}
                                                          for i in range(4)},
                           engine + '_worker': {'returncode': 0, 'status_artifact': 'ok', 'oom_kills_delta': 0,
                                                'provenance': {'process_cpu_affinity': [4, 5, 6, 7],
                                                               'client_cgroup_memory_max_bytes': 8 << 30,
                                                               'redis_library': {'sha256': digest(revision)}}}})
        records.append(record)
    (directory / 'queries.sha256').write_text('\n'.join(manifest) + '\n')
    (directory / 'queries.jsonl').write_text('\n'.join(json.dumps(row) for row in records) + '\n')


class SelectedSuiteAuditTest(unittest.TestCase):
    def test_single_pass_audit_still_requires_every_execution_to_validate(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)/'single'
            make_suite(root, 'ssb', BASELINE)
            result = audit_ec2_results.audit([root], suite_names=['ssb'])
            self.assertEqual(result['validated_executions'], 13*16)
            path = root/'ssb/queries.jsonl'
            rows = [json.loads(line) for line in path.read_text().splitlines()]
            rows[0]['redis_validated_executions'] = 3
            path.write_text('\n'.join(json.dumps(row) for row in rows)+'\n')
            with self.assertRaisesRegex(ValueError, 'incomplete execution/validation'):
                audit_ec2_results.audit([root], suite_names=['ssb'])

    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.directory = Path(self.temp.name)
        self.baseline, self.control = [self.directory / name for name in ('baseline', 'control')]
        for root, revision in ((self.baseline, BASELINE), (self.control, CONTROL)):
            for suite in ('ssb', 'tpch'):
                make_suite(root, suite, revision)

    def check(self, suites=('ssb', 'tpch'), revision=CONTROL):
        return audit_selected_suites.audit_selected(self.baseline, self.control, revision, suites)

    def change_json(self, path, change):
        value = json.loads(path.read_text())
        change(value)
        path.write_text(json.dumps(value))

    def change_rows(self, suite, change):
        path = self.control / suite / 'queries.jsonl'
        records = [json.loads(line) for line in path.read_text().splitlines()]
        change(records)
        path.write_text('\n'.join(json.dumps(row) for row in records) + '\n')

    def test_explicit_partial_scope_counts_each_pass_separately(self):
        result = self.check()
        self.assertEqual(result['scope']['selected_suites'], ['ssb', 'tpch'])
        self.assertEqual(result['scope']['omitted_suites'], ['tpcds'])
        self.assertFalse(result['scope']['all_three_suites_complete'])
        self.assertEqual(result['scope']['queries_per_pass'], 35)
        self.assertEqual(result['control']['validated_executions'], 560)
        self.assertEqual(result['baseline']['validated_executions'], 560)
        self.assertEqual(result['validated_executions'], 1120)
        for suites in result['passes'].values():
            self.assertEqual(set(suites), {'ssb', 'tpch'})
        self.assertFalse((self.control / 'tpcds').exists())

    def test_default_audit_still_requires_all_three_suites(self):
        with self.assertRaises(FileNotFoundError):
            audit_ec2_results.audit([self.baseline, self.control])
        with self.assertRaises(FileNotFoundError):
            paired_report.compare(self.baseline, self.control)
        with self.assertRaises(FileNotFoundError):
            self.check(('ssb', 'tpch', 'tpcds'))

    def test_ssb_only_comparison_has_no_spurious_q1(self):
        _, comparison = paired_report.compare(self.baseline, self.control, suite_names=['ssb'])
        self.assertIsNone(comparison['tpch_q1'])
        self.assertEqual(set(comparison['suites']), {'ssb'})
        result = self.check(['ssb'])
        self.assertEqual(result['control']['validated_executions'], 13 * 16)
        self.assertEqual(result['scope']['omitted_suites'], ['tpch', 'tpcds'])

    def test_invalid_or_duplicate_selection_and_wrong_source_refused(self):
        for suites in ([], ['ssb', 'ssb'], ['unknown']):
            with self.subTest(suites=suites), self.assertRaises(ValueError):
                self.check(suites)
        for revision in ('main', 'c' * 40, CONTROL.upper()):
            with self.subTest(revision=revision), self.assertRaises(ValueError):
                self.check(revision=revision)
        self.change_json(self.control / 'ssb' / 'environment.json',
                         lambda value: value.update(driver_source_commit='c' * 40))
        with self.assertRaisesRegex(ValueError, 'pins differ across selected suites'):
            self.check()

    def test_failed_or_incomplete_validation_refused(self):
        self.change_rows('tpch', lambda rows: rows[0].update(redis_validated_executions=3))
        with self.assertRaisesRegex(ValueError, 'incomplete execution/validation'):
            self.check()
        make_suite(self.control, 'tpch', CONTROL)
        self.change_rows('tpch', lambda rows: rows[0].update(clickhouse_status='error'))
        with self.assertRaisesRegex(ValueError, 'incomplete execution/validation'):
            self.check()
        make_suite(self.control, 'tpch', CONTROL)
        self.change_rows('tpch', lambda rows: rows.pop())
        with self.assertRaisesRegex(ValueError, 'incomplete or duplicate queries'):
            self.check()

    def test_changed_sql_harness_resources_and_qpf_proofs_refused(self):
        for filename, change in (
            ('environment.json', lambda value: value.update(harness_file_sha256={'run.py': digest('different')})),
            ('metadata.json', lambda value: value.update(client_threads=8)),
        ):
            with self.subTest(filename=filename):
                make_suite(self.control, 'ssb', CONTROL)
                self.change_json(self.control / 'ssb' / filename, change)
                with self.assertRaises(ValueError):
                    self.check()
        make_suite(self.control, 'ssb', CONTROL)
        (self.control / 'ssb' / 'queries' / '1.sql').write_text('modified bytes without matching manifest')
        with self.assertRaises(AssertionError):
            self.check()
        make_suite(self.control, 'ssb', CONTROL)
        self.change_json(self.control / 'ssb' / 'redis-postflight.json',
                         lambda value: value.update(qpf={'active': True, 'scaling_factor': 1}))
        with self.assertRaises(AssertionError):
            self.check()

    def test_missing_artifact_and_wrong_redis_library_refused(self):
        self.change_rows('ssb', lambda rows: rows[0]['duckdb_result_artifacts'].pop('3'))
        with self.assertRaises(AssertionError):
            self.check()
        make_suite(self.control, 'ssb', CONTROL)
        self.change_rows('ssb', lambda rows: rows[0]['redis_worker']['provenance']['redis_library'].update(sha256=digest('wrong')))
        with self.assertRaises(AssertionError):
            self.check()

    def test_cli_scope_output_and_optimized_python_refusal(self):
        output = self.directory / 'selected-audit.json'
        command = [sys.executable, audit_selected_suites.__file__, str(self.baseline), str(self.control),
                   '--control-revision', CONTROL, '--suites', 'ssb', 'tpch', '--output', str(output)]
        completed = subprocess.run(command, check=True, capture_output=True, text=True)
        self.assertIn('control executions: 560', completed.stdout)
        self.assertEqual(json.loads(output.read_text())['scope']['omitted_suites'], ['tpcds'])
        output.unlink()
        optimized = subprocess.run([command[0], '-O'] + command[1:], capture_output=True, text=True)
        self.assertNotEqual(optimized.returncode, 0)
        self.assertFalse(output.exists())


if __name__ == '__main__':
    unittest.main()
