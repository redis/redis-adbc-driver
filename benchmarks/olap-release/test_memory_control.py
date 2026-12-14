"""Offline memory control checks; no Redis, Docker, EC2 or network operations."""
import copy
import hashlib
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import call, patch

from ec2 import memory_control as memory


def digest(text):
    return hashlib.sha256(text.encode()).hexdigest()


class MemoryControlTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(); self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name); self.profiles = self.root/'profiles'
        self.data = {}
        for suite, queries in memory.QUERIES.items():
            method = {'suite': suite, 'baseline_source_commit': 'a'*40, 'changed_source_commit': 'b'*40,
                      'memory_test_sha256': digest('test'), 'binary_sha256': {m: digest(suite+m) for m in memory.PINS},
                      'query_sha256': {q: digest(suite+q) for q in queries}, 'fresh_client_process': True,
                      'repeats': 3, 'heap_sample_interval_ms': 10, 'client_cpu_set': '4-7',
                      'client_memory_limit_bytes': 8 << 30, 'allocator': 'Go Arrow',
                      'profilers_ping_diagnostics': False, 'telemetry_disabled': True,
                      'query_workers': 4, 'query_worker_budget': 4, 'hash_batch_reads': False,
                      'rss_measurement': 'Linux proc-status VmRSS/VmHWM, same-snapshot pairs; ru_maxrss separate'}
            proof = {'distribution': 'Redis Software', 'mode': 'RAM', 'status': 'active',
                     'qpf': {'active': True, 'scaling_factor': 4}, 'search_workers': 6, 'sched_policy': 'mnp',
                     'conns': 32, 'active_primary_shards': 1, 'resp_version': 3,
                     'tls_certificate_verification': True, 'eviction_policy': 'noeviction'}
            rows = []
            for mode in memory.PINS:
                for q in queries:
                    p = self.profiles/suite/f'q{q}-{mode}'; p.mkdir(parents=True)
                    primary = {'method': {'driver_source_commit': method[mode+'_source_commit'],
                                         'query_sha256': method['query_sha256'][q]},
                               'query_metrics': [{'rows': 4, 'typed_multiset_sha256': digest(suite+q),
                                                  'allocated_bytes': n << 20} for n in (2, 6, 4)]}
                    (p/'summary.json').write_text(json.dumps(primary))
                    for n in range(3):
                        r = {k: 100 for k in memory.METRICS}
                        for when in ('before', 'after_fetch'): r['client_cgroup_'+when+'_max_bytes'] = 8 << 30
                        r.update(mode=mode, query_id=q, repeat=n, rows=4, typed_multiset_sha256=digest(suite+q),
                                 memory_control=True, goos='linux', gomaxprocs=4, client_cpu_allowed_list='4-7',
                                 elapsed_seconds_instrumented=1.0)
                        rows.append(r)
            self.data[suite] = {'method': method, 'preflight': copy.deepcopy(proof),
                                'postflight': copy.deepcopy(proof), 'records': rows}

    def check(self, data=None):
        return memory.validate(self.data['tpch'] if data is None else data, self.profiles)

    def test_complete_controls_and_whitelist(self):
        self.data['tpch']['private'] = 'rediss://private'
        self.data['tpch']['method']['private'] = 'password'
        self.data['tpch']['records'][0]['private'] = '/opt/private'
        output = self.check(); text = json.dumps(output)
        self.assertEqual(len(output['records']), 12)
        self.assertNotIn('private', text); self.assertNotIn('password', text)
        self.assertIn('lower bound', text); self.assertIn('startup', text)

    def test_missing_or_duplicate_execution_refused(self):
        for rows in (self.data['tpch']['records'][:-1], self.data['tpch']['records']+[self.data['tpch']['records'][0]]):
            data = copy.deepcopy(self.data['tpch']); data['records'] = rows
            with self.assertRaises(ValueError): self.check(data)

    def test_invalid_metrics_or_actual_resources_refused(self):
        for key, value in [('heap_alloc_before_bytes', -1), ('heap_samples', 1), ('process_rss_before_bytes', 101),
                           ('client_cgroup_after_fetch_max_bytes', 1), ('heap_alloc_post_gc_bytes', float('nan')),
                           ('gomaxprocs', 8), ('client_cpu_allowed_list', '0-3'), ('elapsed_seconds_instrumented', float('inf'))]:
            data = copy.deepcopy(self.data['tpch']); data['records'][0][key] = value
            with self.assertRaises(ValueError, msg=key): self.check(data)

    def test_same_snapshot_rss_pair_separate_from_rusage(self):
        data = copy.deepcopy(self.data['tpch'])
        data['records'][0]['process_rusage_peak_rss_bytes'] = 99
        self.assertEqual(self.check(data)['records'][0]['process_lifetime_peak_rss_bytes'], 100)
        data['records'][0]['process_proc_status_hwm_after_fetch_bytes'] = 99
        with self.assertRaisesRegex(ValueError, 'same-snapshot'): self.check(data)

    def test_pin_query_digest_and_qpf_refused(self):
        for mutate in (lambda d: d['method'].update(baseline_source_commit='c'*40),
                       lambda d: d['method']['query_sha256'].update({'1': digest('other')}),
                       lambda d: d['records'][0].update(typed_multiset_sha256=digest('other')),
                       lambda d: d['postflight']['qpf'].update(active=False),
                       lambda d: d['method'].update(fresh_client_process=False)):
            data = copy.deepcopy(self.data['tpch']); mutate(data)
            with self.assertRaises(ValueError): self.check(data)

    def test_collection_requires_both_suites_and_matching_test(self):
        output = self.root/'output'
        for suite, data in self.data.items():
            p = output/suite; p.mkdir(parents=True); (p/'summary.json').write_text(json.dumps(data))
        self.assertEqual(memory.audit(output, self.profiles)['validated_executions'], 24)
        changed = self.data['tpcds']; changed['method']['memory_test_sha256'] = digest('other')
        (output/'tpcds/summary.json').write_text(json.dumps(changed))
        with self.assertRaises(ValueError): memory.audit(output, self.profiles)
        (output/'tpcds/summary.json').unlink()
        with self.assertRaises(FileNotFoundError): memory.audit(output, self.profiles)

    def test_report_medians_trials_units_and_incomplete_refusal(self):
        output = self.root/'output'
        for suite, data in self.data.items():
            for r in data['records']:
                r['sampled_heap_alloc_peak_bytes'] = (1, 3, 2)[r['repeat']] << 20
            p = output/suite; p.mkdir(parents=True); (p/'summary.json').write_text(json.dumps(data))
        text = memory.report(output, self.profiles)
        self.assertIn('[TPCH Q1 baseline](tpch/summary.json) | 2.000', text)
        self.assertIn('TPCH Q1 baseline / 0 | 1.000', text)
        self.assertIn('TPCH Q1 baseline / 1 | 3.000', text)
        self.assertIn('TPCH Q1 baseline / 2 | 2.000', text)
        self.assertIn('../profiles/tpch/q1-baseline/summary.json) | 4.000 | 2.000 / 6.000 / 4.000', text)
        for scope in ('lower bound', 'charged page cache', 'not native timing', 'universal peak-memory', 'MiB'):
            self.assertIn(scope, text)
        primary = self.profiles/'tpch/q1-baseline/summary.json'
        data = json.loads(primary.read_text()); data['query_metrics'][0]['allocated_bytes'] = -1
        primary.write_text(json.dumps(data))
        with self.assertRaisesRegex(ValueError, 'TotalAlloc'): memory.report(output, self.profiles)
        (output/'tpcds/summary.json').unlink()
        with self.assertRaises(FileNotFoundError): memory.report(output, self.profiles)

    def test_generated_launcher_and_worker_compile_without_live_calls(self):
        cfg = {'suite': 'tpch'}; (self.root/'config.json').write_text(json.dumps(cfg))
        p = self.root/'results/tpch'; p.mkdir(parents=True)
        rows = [{e+'_status': 'ok' for e in ('redis', 'duckdb', 'postgresql', 'clickhouse')} for _ in range(22)]
        for r in rows: r.update({e+'_validated_executions': 4 for e in ('redis', 'duckdb', 'postgresql', 'clickhouse')})
        (p/'queries.jsonl').write_text('\n'.join(json.dumps(r) for r in rows))
        text = memory.launch({'root': str(self.root), 'prefix': 'owned'}, 'memory', 'a'*40, 'b'*40, b'// test source')
        code = text.split("\n", 1)[1].rsplit('\nPY', 1)[0]
        def run(args, **kwargs):
            self.assertIn(args[0], ('systemctl', 'systemd-run'))
            return subprocess.CompletedProcess(args, 1 if args[1:3] == ['is-active', '--quiet'] else 0)
        with patch('subprocess.run', side_effect=run): exec(compile(code, '<launcher>', 'exec'), {})
        worker = (self.root/'memory-memory/run.py').read_text(); compile(worker, '<worker>', 'exec')
        self.assertIn("'--rm'", worker); self.assertIn("'-test.count=1'", worker)
        self.assertNotIn('cpuprofile', worker); self.assertNotIn('memprofile', worker)
        self.assertIn("repo/'go/build/test-tls/ca.pem'", worker)
        # Execute the generated worker too: all OS/service commands are mocks,
        # proving nested interpolation, JSON extraction and twelve fresh runs.
        private = self.root/'private'; private.mkdir()
        (private/'connection.json').write_text(json.dumps({'uri': 'rediss://test.invalid'}))
        for q in memory.QUERIES['tpch']:
            sql = self.root/'results/tpch/queries'/(q+'.sql'); sql.parent.mkdir(exist_ok=True)
            sql.write_text(q)
        docker_calls = []; existing_payload = None
        def fake_run(args, **kwargs):
            args = list(args)
            if args[:2] == ['git', '-C']:
                (Path(args[-2])/'go').mkdir(parents=True, exist_ok=True)
                if existing_payload is not None:
                    (Path(args[-2])/'go/olap_query_memory_test.go').write_bytes(existing_payload)
            elif args[:3] == ['go', 'test', '-c']:
                Path(args[args.index('-o')+1]).write_bytes(b'binary')
            elif args[0] == 'nsenter':
                proof = self.root/'public-export/tpch/redis-postflight.json'; proof.parent.mkdir(parents=True, exist_ok=True)
                proof.write_text(json.dumps(self.data['tpch']['preflight']))
            else:
                self.assertEqual(args[0], 'chown')
            return subprocess.CompletedProcess(args, 0)
        def fake_output(args, **kwargs):
            args = list(args)
            if args[:2] == ['git', '-C']:
                return ('a' if Path(args[2]).name == 'baseline-source' else 'b')*40+'\n'
            if args[:2] == ['docker', 'inspect']: return '1\n'
            self.assertEqual(args[:2], ['docker', 'run']); docker_calls.append(args)
            query = Path(next(x.split('=', 1)[1] for x in args if x.startswith('REDIS_OLAP_MEMORY_SQL_FILE='))).stem
            record = copy.deepcopy(self.data['tpch']['records'][0])
            for key in ('mode', 'query_id', 'repeat'): record.pop(key)
            record['typed_multiset_sha256'] = digest('tpch'+query)
            return '    test.go:1: '+json.dumps(record, separators=(',', ':'))+'\nPASS\n'
        with patch('subprocess.run', side_effect=fake_run), patch('subprocess.check_output', side_effect=fake_output):
            exec(compile(worker, '<worker>', 'exec'), {})
        self.assertEqual(len(docker_calls), 12)
        result = json.loads((self.root/'memory-memory/summary.json').read_text())
        self.assertEqual(len({(r['mode'], r['query_id'], r['repeat']) for r in result['records']}), 12)
        self.assertTrue(all('-test.count=1' in args and '--rm' in args for args in docker_calls))
        existing_payload = b'// test source'; docker_calls.clear()
        with patch('subprocess.run', side_effect=fake_run), patch('subprocess.check_output', side_effect=fake_output):
            exec(compile(worker, '<worker-existing>', 'exec'), {})
        self.assertEqual(len(docker_calls), 12)
        existing_payload = b'// different source'; docker_calls.clear()
        with patch('subprocess.run', side_effect=fake_run), patch('subprocess.check_output', side_effect=fake_output):
            with self.assertRaisesRegex(AssertionError, 'existing memory test differs'):
                exec(compile(worker, '<worker-mismatch>', 'exec'), {})
        self.assertEqual(docker_calls, [])

    def test_collect_busy_failure_and_bounded_wait(self):
        host = {'root': str(self.root), 'prefix': 'owned'}
        p = self.root/'memory-check'; p.mkdir(); (p/'summary.json').write_text('{}')
        def source(wait):
            return memory.collect_script(host, 'check', wait).split('\n', 1)[1].rsplit('\nPY', 1)[0]
        with patch('subprocess.run', return_value=subprocess.CompletedProcess([], 0)):
            with self.assertRaisesRegex(RuntimeError, 'still active'): exec(source(False), {})
        with patch('subprocess.run', return_value=subprocess.CompletedProcess([], 0)), patch('time.monotonic', side_effect=[0, 541]):
            with self.assertRaises(TimeoutError): exec(source(True), {})
        with patch('subprocess.run', return_value=subprocess.CompletedProcess([], 1)), patch('subprocess.check_output', return_value='failed'):
            with self.assertRaisesRegex(RuntimeError, 'service failed'): exec(source(True), {})
        with patch('subprocess.run', side_effect=[subprocess.CompletedProcess([], n) for n in [0, 0, 1]]), \
             patch('subprocess.check_output', return_value='success\n'), \
             patch('time.monotonic', side_effect=[0, 1, 2]), patch('time.sleep') as sleep:
            exec(source(True), {})
            self.assertEqual(sleep.call_args_list, [call(2), call(2)])


if __name__ == '__main__': unittest.main()
