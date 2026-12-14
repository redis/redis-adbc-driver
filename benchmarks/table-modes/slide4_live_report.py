"""Reject incomplete four-mode evidence, then summarize slide 4's three cases."""
import argparse
from collections import Counter
import json
import math
from pathlib import Path
import re
import statistics

MODES = ('managed', 'unmanaged', 'live', 'redis_py')
CASES = {'point_read': ('points', 3), 'full_scan': ('reads', 6), 'sql_insert': ('writes', 3)}


def summarize(data):
    if data.get('status') != 'complete' or data.get('failures'):
        raise ValueError('Require successful, complete evidence with no failures')
    meta = data['metadata']
    assert meta['modes'] == list(MODES)
    assert re.fullmatch('[0-9a-f]{40}', meta['driver_source_commit'])
    assert re.fullmatch('[0-9a-f]{64}', meta['driver_sha256'])
    assert meta['old_private_source_reused'] is False
    assert meta['client_cpus'] == [4, 5, 6, 7]
    assert meta['client_memory_limit_bytes'] == 4294967296
    assert meta['gomaxprocs'] == '4' and meta['tls'] and meta['protocol'] == 3
    for server in [meta['initial_server'], data['final_server']]:
        assert server['distribution'] == 'Redis Software' and server['mode'] == 'RAM'
        assert server['factor'] == 4 and server['workers'] == 6
        assert server['routing'] == 'mnp' and server['connections'] == 32
        assert server['memory_bytes'] == 4294967296
        assert server['primary_shards'] == 1 and server['noeviction']
    assert data['owned_database_verified_empty'] and data['client_memory_events']['oom_kill'] == 0
    proofs = data['live_registration_proofs']
    assert {p['case'] for p in proofs} == {'point_read', 'full_scan'}
    assert all(p['data_owner'] == 'application' and p['index_owner'] == 'driver'
               and p['live_tables_option'] and p['sql_values_and_types_verified'] for p in proofs)
    result = {'driver_source_commit': meta['driver_source_commit'], 'cases': {}}
    count = warmups = 0
    for case, (key, repeats) in CASES.items():
        rows = data[key]
        expected = Counter((mode, repeat) for mode in MODES for repeat in range(-1, repeats))
        assert Counter((r['mode'], r['repeat']) for r in rows) == expected, case
        cells = {}
        for row in rows:
            assert row['case'] == case and row['validated'] and row['exact_arrow_types']
            assert row['warmup'] == (row['repeat'] == -1)
            if case == 'point_read':
                assert row['operations'] == len(row['latency_ns']) == 32
                assert row['rows_per_result'] == 1 and row['columns'] == 4
                assert all(isinstance(v, int) and v > 0 for v in row['latency_ns'])
            else:
                assert math.isfinite(row['seconds']) and row['seconds'] > 0
                assert row['columns'] == 105
                assert row['rows'] == (100000 if case == 'full_scan' else 10000)
                assert row['readers' if case == 'full_scan' else 'writers'] == 1
                assert row['batch_rows'] == (4096 if case == 'full_scan' else 1000)
                if case == 'sql_insert':
                    assert row['api'] == ('hset' if row['mode'] == 'redis_py' else 'sql')
            count += 1
            warmups += row['warmup']
        for mode in MODES:
            trials = [r for r in rows if r['mode'] == mode and not r['warmup']]
            values = ([n / 1e6 for r in trials for n in r['latency_ns']]
                      if case == 'point_read' else [r['seconds'] for r in trials])
            cells[mode] = {'value': statistics.median(values), 'unit': 'ms' if case == 'point_read' else 's',
                           'measured_trials': len(trials), 'observations': len(values),
                           'min': min(values), 'max': max(values),
                           'p95': sorted(values)[math.ceil(.95 * len(values)) - 1]}
        result['cases'][case] = cells
    assert (count, warmups) == (60, 12)
    result.update(validated_trials=count, warmup_trials=warmups, measured_trials=count-warmups,
                  point_results_validated=16 * 32, caller_retries=0,
                  exact_arrow_types_and_complete_values_checked=True)
    return result


def table(summary):
    lines = ['| Scenario | Managed ADBC | Unmanaged ADBC | Live ADBC | redis-py + hiredis |',
             '|---|---:|---:|---:|---:|']
    for case, label in [('point_read', 'Point read, p50 (ms)'),
                        ('full_scan', 'Fetch 100K rows, total (s)'),
                        ('sql_insert', 'Insert 10K rows, total (s)')]:
        lines.append('| ' + label + ' | ' + ' | '.join(
            f"{summary['cases'][case][mode]['value']:.3f}" for mode in MODES) + ' |')
    return '\n'.join(lines) + '\n'


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('results', type=Path)
    p.add_argument('--output', type=Path, required=True)
    a = p.parse_args()
    summary = summarize(json.loads(a.results.read_text()))
    a.output.mkdir(parents=True, exist_ok=True)
    (a.output / 'summary.json').write_text(json.dumps(summary, indent=2, allow_nan=False) + '\n')
    (a.output / 'TABLE.md').write_text(table(summary))
    print('PASS: 60 trials, all four modes, exact types/values, RAM/4x QPF and empty owned database')


if __name__ == '__main__':
    main()
