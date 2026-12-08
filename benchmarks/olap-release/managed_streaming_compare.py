"""Audit and compare two complete source-pinned Linux actual-TCP controls.

Run against the parent directory containing control/, candidate/ and the saved
environment.json. Inputs are sanitized receipts, never raw operational logs.
"""
import argparse
import json
import math
from pathlib import Path
import re
from statistics import median

import managed_streaming_report as controls

NETWORK = 'fresh Docker client with network none; loopback peer and driver in same process'
TIMED = ('ns/op', 'B/op', 'allocs/op', 'peak-buffer-cap-B', 'retained-buffer-cap-B')
MEMORY = ('elapsed_seconds_instrumented', 'allocated_bytes', 'allocated_objects',
          'process_cpu_user_seconds', 'process_cpu_system_seconds', 'heap_alloc_before_bytes',
          'heap_alloc_after_fetch_bytes', 'heap_alloc_post_gc_bytes', 'sampled_heap_alloc_peak_bytes',
          'process_lifetime_rusage_peak_rss_bytes', 'peak_buffer_capacity_bytes', 'retained_buffer_capacity_bytes')
SCOPES = [
    'Control runs precede candidate runs on one host, with three repetitions per condition. '
    'These ordered samples establish no statistical significance or universal improvement.',
    'Actual TCP, full row/key/value validation, allocation counts and capacities use identical test payloads. '
    'RawCmd is a separate control; its unchanged reader can still exhibit timing or memory noise.',
    'Both loopback peer and client share the CPU/memory allocation; these are not Redis server or native C Arrow query measurements.',
    'Timed benchmark trials and fresh-process memory trials are separate. CPU includes both endpoints and full validation.',
    'Sampled heap peak is a 1 ms lower bound including uncollected garbage and both endpoints. '
    'Post-GC heap retains the peer frame, first/last decoded page, connection and allowed cursor buffer.',
    'Lifetime ru_maxrss includes construction and warm-up. Reusable cursor-buffer capacity excludes RawCmd temporary frames; '
    'those frames still contribute to heap/RSS. Retention is capped at 16 MiB, not total process memory.',
    'Positive percentage changes mean increases, negative changes mean decreases. All increases and every trial are preserved; '
    'a lower allocated-byte count does not imply lower retained/peak memory.',
]


def require(ok, message):
    if not ok:
        raise ValueError(message)


def identity(value, size):
    require(type(value) is str and re.fullmatch('[0-9a-f]{'+str(size)+'}', value), 'invalid source/hash identity')
    return value


def difference(before, after):
    baseline, changed = median(before), median(after)
    delta = changed-baseline
    percent = delta/baseline*100 if baseline else None
    require(math.isfinite(delta) and (percent is None or math.isfinite(percent)), 'nonfinite calculated change')
    return {'control_median': baseline, 'candidate_median': changed, 'delta': delta,
            'change_percent': percent, 'control_trials': before, 'candidate_trials': after}


def dependency_proof(raw, data):
    method = data['method']; module = method['module']
    require(raw['driver_source_commit'] == method['driver_source_commit'] and
            raw['binary_sha256'] == method['binary_sha256'], 'binary/source proof differs')
    expected = [['dep', module['Path'], module['Version']]]
    if 'Replace' in module:
        replacement = module['Replace']
        expected.append(['=>', replacement['Path'], replacement['Version'], replacement['Sum']])
    else:
        expected[0].append(module['Sum'])
    require(raw['go_redis_build_entries'] == expected, 'compiled dependency identity differs from manifest')
    require({row['go_version'] for row in data['memory']} == {raw['go_version']}, 'compiled/runtime Go versions differ')
    return {k: raw[k] for k in ('driver_source_commit', 'binary_sha256', 'go_redis_build_entries', 'go_version')}


def environment_receipt(raw, data, sources):
    expected = {'platform': 'Linux EC2', 'instance_type': 'm7g.2xlarge', 'client_cpu_set': '4-7',
                'client_memory_limit_bytes': 8 << 30, 'gomaxprocs': 4, 'network': NETWORK,
                'retained_software_fixture_idle': True}
    require(all(type(raw[k]) is type(v) and raw[k] == v for k, v in expected.items()), 'TCP environment/resources differ')
    require(raw['sources'] == sources and raw['runner_source_commit'] == sources['candidate'], 'environment source pins differ')
    hashes = raw['test_and_runner_sha256']
    require(set(hashes) == {*controls.TEST_FILES, 'managed_streaming_report.py'}, 'unexpected test/runner payload')
    for value in hashes.values(): identity(value, 64)
    test_hashes = {key: hashes[key] for key in controls.TEST_FILES}
    overlays = {}; allowed = {'go/'+name for name in controls.TEST_FILES}
    for mode in ('control', 'candidate'):
        proof = raw['instrumentation'][mode]
        require(proof['production_files_overlaid'] is False and proof['test_source_sha256'] == test_hashes,
                'production overlay or instrumentation hash mismatch')
        tracked, untracked = proof['tracked_test_overlays'], proof['untracked_test_overlays']
        require(type(tracked) is list and type(untracked) is list and
                len(set(tracked+untracked)) == len(tracked+untracked) and set(tracked+untracked) <= allowed,
                'unexpected source overlay')
        require(data[mode]['method']['test_source_sha256'] == test_hashes, 'measured test payload differs from environment')
        overlays[mode] = {'tracked_test_overlays': tracked, 'untracked_test_overlays': untracked,
                          'production_files_overlaid': False, 'test_source_sha256': test_hashes}
    return {**expected, 'sources': sources, 'runner_source_commit': raw['runner_source_commit'],
            'test_and_runner_sha256': hashes, 'instrumentation': overlays}


def compare(control, candidate, environment, proofs, sources):
    require(set(sources) == {'control', 'candidate'}, 'two source pins required')
    for pin in sources.values(): identity(pin, 40)
    require(sources['control'] != sources['candidate'], 'identical driver source pins')
    data = {'control': controls.validate_summary(control), 'candidate': controls.validate_summary(candidate)}
    before, after = (data[mode]['method'] for mode in ('control', 'candidate'))
    for mode in data:
        require(data[mode]['method']['driver_source_commit'] == sources[mode], 'unexpected measured source revision')
        require({(r['goos'], r['goarch']) for r in data[mode]['memory']} == {('linux', 'arm64')}, 'expected Linux ARM64 controls')
    require(before['repeats'] == after['repeats'] == 3, 'expected three repetitions per condition')
    for key in ('benchmark_duration', 'test_source_sha256', 'fresh_memory_processes', 'goredis_module_version'):
        require(before[key] == after[key], 'measurement methods differ')
    require(before['binary_sha256'] != after['binary_sha256'], 'source binaries are identical')
    checked_proofs = {mode: dependency_proof(proofs[mode], data[mode]) for mode in data}
    require(checked_proofs['control']['go_version'] == checked_proofs['candidate']['go_version'], 'Go toolchains differ')
    receipt = environment_receipt(environment, data, sources)
    conditions = []
    for case in controls.CASES:
        for mode in controls.MODES:
            row = {'case': case, 'mode': mode, 'trial_files': {'control': 'control/summary.json', 'candidate': 'candidate/summary.json'}}
            for kind, metrics in (('benchmarks', TIMED), ('memory', MEMORY)):
                values = {name: sorted((r for r in data[name][kind] if r['case'] == case and r['mode'] == mode),
                                      key=lambda r: r['repeat']) for name in data}
                row[kind] = {metric: difference([r[metric] for r in values['control']], [r[metric] for r in values['candidate']])
                             for metric in metrics}
            conditions.append(row)
    return {'verification': 'paired public TCP evidence audit; actual full field validation ran inside each measured Go control',
            'sources': sources, 'repeats': 3, 'benchmark_duration': before['benchmark_duration'],
            'conditions_count': len(conditions), 'timed_trials': 72, 'fresh_memory_trials': 72, 'validated_trials': 144,
            'environment': receipt, 'dependency_proofs': checked_proofs,
            'modules': {name: data[name]['method']['module'] for name in data},
            'limits': SCOPES, 'conditions': conditions}


def cell(metric, divisor=1, digits=3):
    percent = metric['change_percent']
    label = f'{percent:+.2f}%' if percent is not None else 'n/a: zero control'
    return f'{metric["control_median"]/divisor:.{digits}f} / {metric["candidate_median"]/divisor:.{digits}f} ({label})'


def report(data):
    lines = ['# Paired actual-TCP streaming comparison', '',
             f'Control `{data["sources"]["control"]}`; candidate `{data["sources"]["candidate"]}`. '
             f'{data["timed_trials"]} timed trials and {data["fresh_memory_trials"]} separate fresh-process memory trials.', '',
             *('- '+scope for scope in SCOPES), '', 'Values are **control / candidate (relative change)**; all numeric medians and three trial values '
             'per metric are in [comparison.json](comparison.json). Original trials and method hashes are in '
             '[control](control/summary.json) and [candidate](candidate/summary.json). The '
             '[environment receipt](environment.json), [control binary proof](control/dependency-proof.json) and '
             '[candidate binary proof](candidate/dependency-proof.json) bind resources and compiled dependency identities.', '',
             '## Compiled dependency identity', '']
    for mode, module in data['modules'].items():
        text = f'{mode}: `{module["Path"]}@{module["Version"]}`'
        if 'Replace' in module:
            replacement = module['Replace']
            text += f' => **temporary experimental replacement** `{replacement["Path"]}@{replacement["Version"]}`. '
            text += 'This measured binary is not an official merged client release; these measurements do not establish upstream acceptance.'
        else:
            text += '; no module replacement.'
        lines += [text, '']
    lines += ['## Timed complete fetch and full validation', '',
              'Allocation MB below use bytes / 1,000,000. Buffer capacities use MiB (bytes / 1,048,576).', '',
              '| Case / mode | ms/op | Allocated MB/op | Objects/op | Reusable buffer peak MiB | Retained buffer MiB |',
              '|---|---:|---:|---:|---:|---:|']
    for row in data['conditions']:
        m = row['benchmarks']; name = row['case']+' / '+row['mode']
        lines.append('| '+name+' | '+' | '.join((cell(m['ns/op'], 1e6), cell(m['B/op'], 1e6), cell(m['allocs/op'], digits=0),
                     cell(m['peak-buffer-cap-B'], 1 << 20), cell(m['retained-buffer-cap-B'], 1 << 20)))+' |')
    lines += ['', '## Separate instrumented CPU and allocation controls', '',
              '| Case / mode | Elapsed ms | CPU user seconds | CPU system seconds | Allocated MB | Allocated objects |',
              '|---|---:|---:|---:|---:|---:|']
    for row in data['conditions']:
        m = row['memory']; name = row['case']+' / '+row['mode']
        lines.append('| '+name+' | '+' | '.join((cell(m['elapsed_seconds_instrumented'], .001),
                     cell(m['process_cpu_user_seconds'], digits=6), cell(m['process_cpu_system_seconds'], digits=6),
                     cell(m['allocated_bytes'], 1e6), cell(m['allocated_objects'], digits=0)))+' |')
    lines += ['', '## Separate heap and RSS controls', '', 'All sizes below are MiB.', '',
              '| Case / mode | Sampled heap peak | Post-GC retained heap | Lifetime RSS peak | Reusable buffer peak | Retained buffer |',
              '|---|---:|---:|---:|---:|---:|']
    for row in data['conditions']:
        m = row['memory']; name = row['case']+' / '+row['mode']
        lines.append('| '+name+' | '+' | '.join(cell(m[k], 1 << 20) for k in
                     ('sampled_heap_alloc_peak_bytes', 'heap_alloc_post_gc_bytes', 'process_lifetime_rusage_peak_rss_bytes',
                      'peak_buffer_capacity_bytes', 'retained_buffer_capacity_bytes'))+' |')
    return '\n'.join(lines)+'\n'


def read_json(path):
    def reject(value): raise ValueError('nonfinite JSON constant: '+value)
    return json.loads(path.read_text(), parse_constant=reject)


def load(root, sources):
    data = {mode: read_json(root/mode/'summary.json') for mode in ('control', 'candidate')}
    proofs = {mode: read_json(root/mode/'dependency-proof.json') for mode in data}
    return compare(data['control'], data['candidate'], read_json(root/'environment.json'), proofs, sources)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('root', type=Path)
    parser.add_argument('--control-revision', required=True); parser.add_argument('--candidate-revision', required=True)
    parser.add_argument('--audit', action='store_true')
    args = parser.parse_args(); data = load(args.root, {'control': args.control_revision, 'candidate': args.candidate_revision})
    rendered = report(data)
    if args.audit:
        require(read_json(args.root/'comparison.json') == data and (args.root/'COMPARISON.md').read_text() == rendered,
                'saved comparison differs from audited inputs')
    else:
        (args.root/'comparison.json').write_text(json.dumps(data, indent=2, allow_nan=False)+'\n')
        (args.root/'COMPARISON.md').write_text(rendered)
    print('Audited paired actual-TCP trials:', data['validated_trials'])


if __name__ == '__main__':
    main()
