"""Offline paired TCP checks: attestations, matching methods and retained tradeoffs."""
import copy
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

import managed_streaming_compare as comparison
import managed_streaming_report as controls
import test_managed_streaming_report as fixtures


class ManagedStreamingCompareTest(unittest.TestCase):
    def setUp(self):
        helper = fixtures.ManagedStreamingReportTest()
        helper.setUp(); self.addCleanup(helper.doCleanups)
        self.data = {mode: controls.validate_summary(copy.deepcopy(helper.data)) for mode in ('control', 'candidate')}
        self.sources = {'control': '1'*40, 'candidate': '2'*40}
        for mode, data in self.data.items():
            data['method']['driver_source_commit'] = self.sources[mode]
            data['method']['label'] = mode
        candidate = self.data['candidate']; candidate['method']['binary_sha256'] = 'c'*64
        candidate['method']['module'].pop('Sum')
        candidate['method']['module']['Replace'] = {
            'Path': 'github.com/alberttwong/go-redis/v9', 'Version': 'v9.0.0-20261208021352-123456789abc', 'Sum': 'h1:'+'B'*43+'='}
        for row in candidate['benchmarks']:
            if row['mode'] != 'raw':
                row['ns/op'] *= .9; row['B/op'] = int(row['B/op']*.8); row['allocs/op'] -= 10
        # A real tradeoff pattern: fewer allocated bytes but a larger retained
        # cursor buffer, post-GC heap and sampled peak in one streaming case.
        for mode, data in self.data.items():
            for kind in ('benchmarks', 'memory'):
                for row in data[kind]:
                    if row['case'] == 'wide-values-page' and row['mode'] != 'raw':
                        size = (5 if mode == 'control' else 8) << 20
                        if kind == 'benchmarks':
                            row['peak-buffer-cap-B'] = row['retained-buffer-cap-B'] = size
                        else:
                            row['peak_buffer_capacity_bytes'] = row['retained_buffer_capacity_bytes'] = size
                            row['heap_alloc_post_gc_bytes'] = (30 if mode == 'control' else 36) << 20
                            row['sampled_heap_alloc_peak_bytes'] = (40 if mode == 'control' else 42) << 20
        self.proofs = {}
        for mode, data in self.data.items():
            module = data['method']['module']; entries = [['dep', module['Path'], module['Version']]]
            if 'Replace' in module:
                r = module['Replace']; entries.append(['=>', r['Path'], r['Version'], r['Sum']])
            else:
                entries[0].append(module['Sum'])
            self.proofs[mode] = {'driver_source_commit': self.sources[mode], 'binary_sha256': data['method']['binary_sha256'],
                                 'go_redis_build_entries': entries, 'go_version': 'go1.27.4'}
        hashes = self.data['control']['method']['test_source_sha256']
        self.environment = {'platform': 'Linux EC2', 'instance_type': 'm7g.2xlarge', 'client_cpu_set': '4-7',
                            'client_memory_limit_bytes': 8 << 30, 'gomaxprocs': 4, 'network': comparison.NETWORK,
                            'sources': self.sources, 'runner_source_commit': self.sources['candidate'],
                            'test_and_runner_sha256': {**hashes, 'managed_streaming_report.py': 'd'*64},
                            'retained_software_fixture_idle': True, 'instrumentation': {}}
        for mode in self.data:
            self.environment['instrumentation'][mode] = {
                'tracked_test_overlays': [], 'untracked_test_overlays': [],
                'production_files_overlaid': False, 'test_source_sha256': hashes}

    def compare(self):
        return comparison.compare(self.data['control'], self.data['candidate'], self.environment, self.proofs, self.sources)

    def test_all_conditions_trials_and_memory_regressions_preserved(self):
        result = self.compare()
        self.assertEqual((result['conditions_count'], result['timed_trials'], result['fresh_memory_trials'], result['validated_trials']),
                         (12, 72, 72, 144))
        row = next(r for r in result['conditions'] if r['case'] == 'wide-values-page' and r['mode'] != 'raw')
        self.assertEqual(row['benchmarks']['retained-buffer-cap-B']['change_percent'], 60)
        self.assertEqual(row['memory']['heap_alloc_post_gc_bytes']['change_percent'], 20)
        self.assertEqual(row['memory']['sampled_heap_alloc_peak_bytes']['change_percent'], 5)
        self.assertEqual(len(row['benchmarks']['B/op']['control_trials']), 3)
        self.assertLess(row['benchmarks']['B/op']['change_percent'], 0)
        rendered = comparison.report(result)
        for text in ('+60.00%', '+20.00%', '+5.00%', 'temporary experimental replacement', 'no statistical significance',
                     'RawCmd temporary frames', 'control/summary.json', 'candidate/summary.json', 'CPU system seconds'):
            self.assertIn(text, rendered)
        raw = next(r for r in result['conditions'] if r['mode'] == 'raw')
        self.assertIsNone(raw['benchmarks']['retained-buffer-cap-B']['change_percent'])
        self.assertIn('n/a: zero control', rendered)

    def test_compiled_source_binary_checksum_and_toolchain_mismatch_refused(self):
        for mutate in (lambda p: p['candidate'].update(binary_sha256='a'*64),
                       lambda p: p['control'].update(driver_source_commit='f'*40),
                       lambda p: p['candidate'].update(go_version='go1.27.3'),
                       lambda p: p['candidate']['go_redis_build_entries'][-1].__setitem__(-1, 'wrong-checksum'),
                       lambda p: p['candidate'].update(go_redis_build_entries=[])):
            original = self.proofs; self.proofs = copy.deepcopy(original); mutate(self.proofs)
            with self.assertRaises(ValueError): self.compare()
            self.proofs = original

    def test_cpu_memory_network_and_isolation_receipts_refused(self):
        for key, value in [('client_cpu_set', '0-3'), ('client_memory_limit_bytes', 4 << 30), ('gomaxprocs', 8),
                           ('network', 'host network'), ('retained_software_fixture_idle', False)]:
            original = self.environment; self.environment = copy.deepcopy(original); self.environment[key] = value
            with self.assertRaises(ValueError, msg=key): self.compare()
            self.environment = original
        for field, value in [('production_files_overlaid', True), ('tracked_test_overlays', ['go/managed_raw_cursor.go'])]:
            original = self.environment; self.environment = copy.deepcopy(original)
            self.environment['instrumentation']['control'][field] = value
            with self.assertRaises(ValueError, msg=field): self.compare()
            self.environment = original

    def test_measurement_method_or_payload_drift_refused(self):
        for mutate in (lambda d: d['method'].update(benchmark_duration='1s'),
                       lambda d: d['method']['test_source_sha256'].update({controls.TEST_FILES[0]: 'e'*64}),
                       lambda d: d['benchmarks'].pop(),
                       lambda d: d['memory'].append(d['memory'][0]),
                       lambda d: d['memory'][0].update(goos='darwin'),
                       lambda d: d['memory'][0].update(process_cpu_user_seconds=float('nan'))):
            original = self.data['candidate']; self.data['candidate'] = copy.deepcopy(original); mutate(self.data['candidate'])
            with self.assertRaises(ValueError): self.compare()
            self.data['candidate'] = original

    def test_consistent_canonical_dependency_drift_refused(self):
        # Both the supplied manifest and compiled-binary receipt agree, so
        # per-binary checks alone cannot detect a different client baseline.
        method = self.data['candidate']['method']
        method['goredis_module_version'] = 'v9.25.0'
        method['module']['Version'] = 'v9.25.0'
        self.proofs['candidate']['go_redis_build_entries'][0][2] = 'v9.25.0'
        with self.assertRaisesRegex(ValueError, 'measurement methods differ'):
            self.compare()

    def test_unknown_operational_fields_excluded(self):
        self.environment['private_endpoint'] = 'rediss://private'
        self.proofs['control']['private_path'] = '/private/deployment'
        self.data['candidate']['method']['private'] = 'credential'
        result = json.dumps(self.compare())
        for text in ('rediss://private', '/private/deployment', 'credential'):
            self.assertNotIn(text, result)

    def test_cli_reproducible_audit_and_stale_report_refusal(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            for mode in self.data:
                (root/mode).mkdir()
                (root/mode/'summary.json').write_text(json.dumps(self.data[mode]))
                (root/mode/'dependency-proof.json').write_text(json.dumps(self.proofs[mode]))
            (root/'environment.json').write_text(json.dumps(self.environment))
            command = [sys.executable, comparison.__file__, str(root), '--control-revision', self.sources['control'],
                       '--candidate-revision', self.sources['candidate']]
            subprocess.run(command, check=True, capture_output=True)
            saved = (root/'comparison.json').read_bytes(), (root/'COMPARISON.md').read_bytes()
            subprocess.run(command+['--audit'], check=True, capture_output=True)
            self.assertEqual(saved, ((root/'comparison.json').read_bytes(), (root/'COMPARISON.md').read_bytes()))
            (root/'COMPARISON.md').write_text('increases omitted')
            self.assertNotEqual(subprocess.run(command+['--audit'], capture_output=True).returncode, 0)
            (root/'environment.json').write_text('{"unexpected":NaN}')
            with self.assertRaises(ValueError): comparison.load(root, self.sources)
