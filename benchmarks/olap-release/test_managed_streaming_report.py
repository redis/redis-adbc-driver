"""Offline parser, completeness, provenance and runner checks; no network calls."""
import argparse
import copy
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import managed_streaming_report as report


class ManagedStreamingReportTest(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(); self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        module = {'Path': 'github.com/redis/go-redis/v9', 'Version': 'v9.24.1', 'Sum': 'h1:'+'A'*43+'=',
                  'Dir': '/private/module/cache', 'GoMod': '/private/cache/go.mod'}
        method = {'driver_source_commit': '1'*40, 'goredis_module_version': 'v9.24.1', 'label': 'test-control',
                  'binary_sha256': 'a'*64, 'test_source_sha256': {name: 'b'*64 for name in report.TEST_FILES},
                  'repeats': 3, 'fresh_memory_processes': True, 'benchmark_duration': '300ms', 'module': module}
        self.data = {'method': method, 'benchmarks': [], 'memory': []}
        for case, (rows, columns, pages, size) in report.CASES.items():
            for mode in report.MODES:
                peak = 32 << 20 if case.startswith('oversized-') else 8 << 20
                retained = 0 if case.startswith('oversized-') else peak
                if mode == 'raw': peak = retained = 0
                for n in range(3):
                    bench = {'case': case, 'mode': mode, 'repeat': n, 'iterations': 10,
                             'ns/op': (1, 3, 2)[n]*1000000, 'B/op': 1000+n, 'allocs/op': 100+n,
                             'frame-B': size, 'pages/op': pages, 'peak-buffer-cap-B': peak, 'retained-buffer-cap-B': retained}
                    memory = {name: 40 << 20 for name in report.BYTE_FIELDS}
                    memory.update(case=case, mode=mode, repeat=n, goos='linux', goarch='arm64', go_version='go1.27.4',
                                  process_scope=report.SCOPE, complete_binary_rows_validated=True,
                                  rows_per_page=rows, columns=columns, pages=pages, frame_bytes=size,
                                  heap_sample_interval_ms=1, heap_samples=4, elapsed_seconds_instrumented=0.01,
                                  process_cpu_user_seconds=0.005, process_cpu_system_seconds=0.001,
                                  peak_buffer_capacity_bytes=peak, retained_buffer_capacity_bytes=retained)
                    self.data['benchmarks'].append(bench); self.data['memory'].append(memory)

    def test_complete_whitelist_medians_and_scopes(self):
        self.data['method']['private'] = 'rediss://secret'
        self.data['memory'][0]['private'] = '/private/deployment'
        checked = report.validate_summary(self.data)
        self.assertEqual(len(checked['benchmarks']), 36); self.assertEqual(len(checked['memory']), 36)
        self.assertNotIn('/private', json.dumps(checked)); self.assertNotIn('secret', json.dumps(checked))
        rendered = report.report(checked)
        self.assertIn('narrow-page / raw | 2.000 | 1001 | 101', rendered)
        for scope in ('lower bound', 'both endpoints', 'full row/key/value validation', 'not Redis', 'Every trial', 'temporary owned frame still allocates'):
            self.assertIn(scope, rendered)

    def test_explicit_temporary_replacement_identity_preserved(self):
        replacement = {'Path': 'github.com/alberttwong/go-redis/v9', 'Version': 'v9.24.2-0.20261208020000-123456789abc',
                       'Sum': 'h1:'+'B'*43+'=', 'Dir': '/private/candidate', 'GoMod': '/private/go.mod'}
        self.data['method']['module']['Replace'] = replacement
        checked = report.validate_summary(self.data)
        self.assertEqual(checked['method']['module']['Replace']['Version'], replacement['Version'])
        self.assertNotIn('/private', json.dumps(checked))
        self.assertIn('Temporary experimental replacement', report.report(checked))
        self.assertIn('not a merged official client release', report.report(checked))
        replacement['Path'] = '/private/local-fork'
        with self.assertRaises(ValueError): report.validate_summary(self.data)

    def test_missing_duplicate_or_wrong_conditions_refused(self):
        for kind in ('benchmarks', 'memory'):
            for change in (lambda rows: rows.pop(), lambda rows: rows.append(rows[0]),
                           lambda rows: rows[0].update(repeat=4)):
                data = copy.deepcopy(self.data); change(data[kind])
                with self.assertRaises(ValueError): report.validate_summary(data)
        for key, value in [('frame_bytes', 12), ('pages', 4), ('columns', 16), ('heap_sample_interval_ms', 10),
                           ('complete_binary_rows_validated', False), ('process_scope', 'server only')]:
            data = copy.deepcopy(self.data); data['memory'][0][key] = value
            with self.assertRaises(ValueError, msg=key): report.validate_summary(data)

    def test_bad_metrics_or_capacity_refused(self):
        for key, value in [('allocated_bytes', -1), ('allocated_objects', True), ('heap_samples', 1),
                           ('sampled_heap_alloc_peak_bytes', 1), ('process_cpu_user_seconds', float('nan')),
                           ('elapsed_seconds_instrumented', 0), ('peak_buffer_capacity_bytes', 1)]:
            data = copy.deepcopy(self.data); data['memory'][0][key] = value
            with self.assertRaises(ValueError, msg=key): report.validate_summary(data)
        data = copy.deepcopy(self.data)
        row = next(r for r in data['memory'] if r['case'] == 'oversized-frame' and r['mode'] != 'raw')
        row['retained_buffer_capacity_bytes'] = 1
        with self.assertRaises(ValueError): report.validate_summary(data)
        for key, value in [('ns/op', float('inf')), ('B/op', 1.5), ('iterations', 0), ('frame-B', 3)]:
            data = copy.deepcopy(self.data); data['benchmarks'][0][key] = value
            with self.assertRaises(ValueError, msg=key): report.validate_summary(data)

    def test_provenance_and_platform_refused(self):
        for key, value in [('driver_source_commit', 'main'), ('goredis_module_version', 'latest'),
                           ('fresh_memory_processes', False), ('repeats', 11), ('benchmark_duration', '0s'),
                           ('binary_sha256', 'x'*64)]:
            data = copy.deepcopy(self.data); data['method'][key] = value
            with self.assertRaises(ValueError): report.validate_summary(data)
        data = copy.deepcopy(self.data); data['method']['module']['Version'] = 'v9.24.0'
        with self.assertRaises(ValueError): report.validate_summary(data)
        data = copy.deepcopy(self.data); data['memory'][0]['goarch'] = 'amd64'
        with self.assertRaises(ValueError): report.validate_summary(data)

    def test_realistic_go_output_parsers(self):
        memory = self.data['memory'][0]
        text = '=== RUN TestManagedStreamingMemory\n    source.go:146: '+json.dumps(memory)+'\n--- PASS: test\nPASS\n'
        self.assertEqual(report.parse_memory(text)['frame_bytes'], memory['frame_bytes'])
        bench = self.data['benchmarks'][0]
        line = 'BenchmarkManagedStreamingPages/narrow-page/raw-4 10 '+ ' '.join(
            f'{bench[k]} {k}' for k in ('ns/op', 'B/op', 'allocs/op', 'frame-B', 'pages/op', 'peak-buffer-cap-B', 'retained-buffer-cap-B'))
        self.assertEqual(report.parse_benchmarks(line+'\nPASS\n')[0]['case'], 'narrow-page')
        for malformed in (text.replace('\nPASS\n', '\nFAIL\n'), text+text, text+'FAIL\n'):
            with self.assertRaises(ValueError): report.parse_memory(malformed)
        with self.assertRaises(ValueError): report.parse_benchmarks(line.replace('1000 B/op', 'nan B/op')+'\nPASS\n')

    def test_runner_executes_all_conditions_in_fresh_processes(self):
        binary = self.root/'fake-test-binary'
        rows = {f'{r["case"]}/{r["mode"]}': r for r in self.data['memory'] if r['repeat'] == 0}
        benches = [r for r in self.data['benchmarks'] if r['repeat'] == 0]
        code = '''#!/usr/bin/env python3
import json,os,sys
assert 'REDIS_URI' not in os.environ
rows=json.loads(ROWS)
benches=json.loads(BENCHES)
if any(a.startswith('-test.bench=') for a in sys.argv):
 for b in benches:
  print('BenchmarkManagedStreamingPages/'+b['case']+'/'+b['mode']+'-4 10 '+' '.join(str(b[k])+' '+k for k in ['ns/op','B/op','allocs/op','frame-B','pages/op','peak-buffer-cap-B','retained-buffer-cap-B']))
else:
 key=os.environ['REDIS_MANAGED_STREAMING_MEMORY_CASE']+'/'+os.environ['REDIS_MANAGED_STREAMING_MEMORY_MODE']
 print('    fake.go:1: '+json.dumps(rows[key]))
print('PASS')
'''.replace('ROWS', repr(json.dumps(rows))).replace('BENCHES', repr(json.dumps(benches)))
        binary.write_text(code); binary.chmod(0o700)
        for name in report.TEST_FILES: (self.root/name).write_text('test source '+name)
        manifest = self.root/'module.json'; manifest.write_text(json.dumps(self.data['method']['module']))
        args = argparse.Namespace(binary=binary, output=self.root/'output', private_logs=self.root/'private',
                                  test_source_root=self.root, source_sha='1'*40, goredis_version='v9.24.1',
                                  method_label='runner-test', repeats=1, benchtime='1x', module_manifest=manifest)
        with patch.dict(os.environ, {'REDIS_URI': 'must-not-reach-child'}): report.run(args)
        data = json.loads((args.output/'summary.json').read_text())
        self.assertEqual(len(data['memory']), 12); self.assertEqual(len(data['benchmarks']), 12)
        self.assertEqual((args.output/'RESULTS.md').read_text(), report.report(data))
        self.assertEqual(len(list(args.private_logs.glob('*.log'))), 13)
        self.assertTrue(all(p.stat().st_mode & 0o777 == 0o600 for p in args.private_logs.glob('*.log')))
        with self.assertRaisesRegex(ValueError, 'output already exists'): report.run(args)
