"""Validate and compare baseline/changed managed-decoder attribution profiles.

Inputs are sanitized profile_report.py summaries, never raw operational logs.
These profiles supplement the independently validated native benchmark reports.
"""
import argparse
import json
import math
from pathlib import Path
import re
from statistics import median

PAIRS = [('tpch', '1'), ('tpch', '9'), ('tpcds', '4'), ('tpcds', '76')]
MODES = ('baseline', 'changed')
METHOD_KEYS = ('profile_test_sha256', 'query_sha256', 'query_workers', 'client_cpu_set',
               'client_memory_limit_bytes', 'memory_profile_rate', 'profile_repeats',
               'ping_probe_interval_ms', 'allocator')
METRICS = ('elapsed_seconds', 'allocated_bytes', 'allocations', 'gcs', 'gc_pause_ns',
           'redis_commands', 'redis_hmget_commands', 'redis_fcall_ro_commands',
           'redis_pipeline_executions', 'connection_read_bytes', 'connection_written_bytes',
           'redis_round_trip_worker_seconds', 'ping_p50_seconds', 'ping_p95_seconds',
           'ping_p99_seconds', 'ping_max_seconds')


def _require(condition, context, reason):
    if not condition:
        raise ValueError(f'{context}: {reason}')


def _digest(value, size, context):
    _require(isinstance(value, str) and re.fullmatch(f'[0-9a-f]{{{size}}}', value),
             context, f'expected lowercase {size}-digit hexadecimal identity')
    return value


def _number(value, context, integer=False):
    _require(type(value) in (int, float) and math.isfinite(value) and value >= 0
             and (not integer or type(value) is int), context,
             'expected a finite nonnegative ' + ('integer' if integer else 'number'))
    return value


def _load(root, suite, query, mode, revision):
    context = f'{suite} Q{query} {mode}'
    data = json.loads((root / suite / f'q{query}-{mode}' / 'summary.json').read_text())
    method = data['method']
    _require(method['driver_source_commit'] == revision, context, 'driver source pin differs')
    _require(method['query_id'] == query, context, 'query ID differs')
    _require(method['hash_batch_reads'] is None, context, 'HASH batching must use the disabled default')
    _require(type(method['profile_repeats']) is int and method['profile_repeats'] == 3,
             context, 'expected exactly three profile repeats')
    _digest(method['profile_test_sha256'], 64, context)
    _digest(method['query_sha256'], 64, context)
    _digest(data['profile_binary_sha256'], 64, context)
    for key in ('query_workers', 'client_memory_limit_bytes', 'memory_profile_rate', 'ping_probe_interval_ms'):
        _require(_number(method[key], context, integer=True) > 0, context, f'{key} must be positive')
    _require(isinstance(method['client_cpu_set'], str)
             and re.fullmatch(r'\d+(?:-\d+)?(?:,\d+(?:-\d+)?)*', method['client_cpu_set']),
             context, 'invalid client CPU set')
    _require(len(data['query_metrics']) == 3, context, 'expected exactly three complete query records')
    for record in data['query_metrics']:
        _digest(record['typed_multiset_sha256'], 64, context)
        _number(record['rows'], context, integer=True)
        for key in METRICS + ('client_user_cpu_seconds', 'client_system_cpu_seconds', 'ping_samples', 'ping_errors'):
            _number(record[key], f'{context} {key}', integer=key in ('ping_samples', 'ping_errors'))
    _number(data['server_cgroup']['cpu_usage_seconds_delta'], context)
    return data


def _summarize(data):
    records = data['query_metrics']
    result = {key: median(record[key] for record in records) for key in METRICS}
    result.update(
        client_cpu_seconds=median(record['client_user_cpu_seconds'] + record['client_system_cpu_seconds']
                                  for record in records),
        server_cpu_seconds_all_three=data['server_cgroup']['cpu_usage_seconds_delta'],
        ping_samples=sum(record['ping_samples'] for record in records),
        ping_errors=sum(record['ping_errors'] for record in records),
    )
    return result


def compare(root, baseline_revision, changed_revision):
    """Return Markdown and sanitized metrics, refusing incomplete/unmatched runs."""
    _digest(baseline_revision, 40, 'baseline revision')
    _digest(changed_revision, 40, 'changed revision')
    _require(baseline_revision != changed_revision, 'revision pins', 'expected different source revisions')
    revisions = (baseline_revision, changed_revision)
    binaries = {}
    tests = set()
    output = []
    for suite, query in PAIRS:
        context = f'{suite} Q{query}'
        data = [_load(Path(root), suite, query, mode, revision)
                for mode, revision in zip(MODES, revisions)]
        a, b = data
        for key in METHOD_KEYS:
            _require(a['method'][key] == b['method'][key], context, f'method {key} changed')
        records = [record for item in data for record in item['query_metrics']]
        _require(len({record['typed_multiset_sha256'] for record in records}) == 1,
                 context, 'typed result digests differ')
        _require(len({record['rows'] for record in records}) == 1, context, 'result row counts differ')
        for mode, item in zip(MODES, data):
            identity = item['profile_binary_sha256']
            key = (suite, mode)
            _require(key not in binaries or binaries[key] == identity,
                     context, f'{mode} binary changed between queries in this suite')
            binaries[key] = identity
            tests.add(item['method']['profile_test_sha256'])
        modes = {mode: _summarize(item) for mode, item in zip(MODES, data)}
        reductions = {key: (100 * (1 - modes['changed'][key] / modes['baseline'][key])
                            if modes['baseline'][key] else None)
                      for key in METRICS + ('client_cpu_seconds', 'server_cpu_seconds_all_three')}
        output.append({
            'suite': suite, 'query': query, 'rows': records[0]['rows'],
            'typed_multiset_sha256': records[0]['typed_multiset_sha256'],
            'baseline_source_commit': baseline_revision, 'changed_source_commit': changed_revision,
            'baseline_binary_sha256': a['profile_binary_sha256'],
            'changed_binary_sha256': b['profile_binary_sha256'],
            'profile_test_sha256': a['method']['profile_test_sha256'],
            'query_sha256': a['method']['query_sha256'],
            **modes, 'reduction_percent': reductions,
        })
    _require(len(tests) == 1, 'profile tests', 'test source changed across the four query pairs')
    return render(output), output


def render(output):
    lines = ['# Managed raw RESP revision profiles', '',
             'Three instrumented executions per revision and query; all six exact typed result multisets and row counts match per query.',
             'HASH batching uses its disabled default. Test, query and client resource settings match within each pair.',
             'These use different driver source binaries; CPU/allocation differences include the full revision change.',
             'They are attribution profiles, not primary native benchmark timings.', '',
             '| Query | Go elapsed s, baseline / changed | Client CPU s, baseline / changed | Server CPU s/3 runs, baseline / changed | Allocated GB, baseline / changed | Allocated bytes reduction | Allocations reduction | PING p99 ms, baseline / changed |',
             '|---|---:|---:|---:|---:|---:|---:|---:|']
    for row in output:
        a, b = row['baseline'], row['changed']
        label = {'tpch': 'TPC-H', 'tpcds': 'TPC-DS'}[row['suite']]
        def pair(key, scale=1):
            return f'{a[key] * scale:.3f} / {b[key] * scale:.3f}'
        def reduction(key):
            value = row['reduction_percent'][key]
            return 'n/a' if value is None else f'{value:.2f}%'
        lines.append(f"| {label} Q{row['query']} | {pair('elapsed_seconds')} | {pair('client_cpu_seconds')} | "
                     f"{pair('server_cpu_seconds_all_three')} | {pair('allocated_bytes', 1e-9)} | "
                     f"{reduction('allocated_bytes')} | {reduction('allocations')} | {pair('ping_p99_seconds', 1000)} |")
    lines += ['', 'Elapsed time, client CPU, allocations and PING percentiles are medians of the three per-run values. Positive reductions mean lower measured values.',
              'Server CPU brackets the complete three-run process, including connection/test setup, profiling and a separate PING connection.',
              'PING percentiles include network and client scheduling; these are not controlled-load tail-latency SLO measurements.',
              'The probe drops missed ticks rather than queuing them. Pipeline dispatch counts are not packet RTTs.',
              'CPU and allocation sampling plus diagnostics perturb these profiles; native C Arrow timings remain in the suite reports.',
              'Binary identity is fixed per revision within each suite; cross-host build paths can produce distinct binaries across suites.',
              'Metric medians, binary/source identities, sample counts and error counts are in revision-comparison.json; per-run measurements remain in each summary.json.',
              'No claim of statistical significance or universal improvement follows from these ordered revision pairs.']
    return '\n'.join(lines) + '\n'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('root', type=Path)
    parser.add_argument('--baseline-revision', required=True)
    parser.add_argument('--changed-revision', required=True)
    args = parser.parse_args()
    markdown, data = compare(args.root, args.baseline_revision, args.changed_revision)
    (args.root / 'REVISION_COMPARISON.md').write_text(markdown)
    (args.root / 'revision-comparison.json').write_text(json.dumps(data, indent=2, allow_nan=False) + '\n')


if __name__ == '__main__':
    main()
