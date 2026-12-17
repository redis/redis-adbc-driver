#!/usr/bin/env python3
"""Summarize diagnostic cases independently; never pool sampled/plain runs."""
import argparse
import csv
import json
import math
from pathlib import Path
import statistics

IDENTITY = ('engine', 'mode', 'stage', 'variant', 'rows', 'indexed', 'encoder',
            'cpu_profile', 'alloc_profile')


def read_json(path, default=None):
    return json.loads(path.read_text()) if path.exists() else default


def number(value):
    try:
        value = float(str(value).strip().replace(',', ''))
        return value if math.isfinite(value) else None
    except (ValueError, TypeError):
        return None


def perf_counts(path, operations):
    """GNU perf stat -x ';': count;unit;event;... . Missing != zero."""
    result = {}
    if not path.exists():
        return result
    for line in path.read_text().splitlines():
        if not line.strip() or line.lstrip().startswith('#'):
            continue
        fields = [s.strip() for s in line.split(';')]
        if len(fields) < 3 or not fields[2]:
            continue
        value, unit, event = number(fields[0]), fields[1], fields[2]
        if event not in result:
            result[event] = {'count': value, 'unit': unit}
        elif value is None or result[event]['count'] is None:
            result[event]['count'] = None
        else:
            result[event]['count'] += value
    for entry in result.values():
        entry['per_operation_including_warmup'] = (
            entry['count']/operations if entry['count'] is not None else None)
    return result


def hash_counters(snapshot):
    result = {}
    for key, value in (snapshot or {}).items():
        if not key.startswith('info_') or not isinstance(value, str):
            continue
        in_section = False
        for line in value.replace('\\r\\n', '\n').splitlines():
            if line.startswith('#'):
                in_section = 'hash_reads' in line.lower()
            elif ':' in line:
                name, raw = line.split(':', 1)
                if in_section or 'hash_reads' in name.lower():
                    try:
                        result[name] = int(raw.strip())
                    except ValueError:
                        pass
    return result


def summarize_case(folder, root, digests):
    records = [json.loads(line) for line in (folder/'operations.jsonl').read_text().splitlines()
               if line.strip()]
    assert len(records) >= 2, f'{folder}: need warmup plus measured operation'
    first = records[0]
    assert [r['iteration'] for r in records] == list(range(len(records))), \
        f'{folder}: missing, duplicate or unordered iterations'
    for record in records:
        assert record['validated'] is True and record['diagnostic_only'] is True, folder
        assert all(record[k] == first[k] for k in IDENTITY), f'{folder}: mixed configurations'
        assert record['rows'] > 0 and record['wall_seconds'] > 0, folder
        assert math.isfinite(record['wall_seconds']), folder
        digests.setdefault(record['rows'], set()).add(record['digest'])
    route = read_json(folder/'route.json')
    assert route and route.get('proxy_bypassed') is True, f'{folder}: missing direct route proof'
    assert route.get('direct_loopback_same_network_namespace') is True, folder
    assert route.get('engine') == first['engine'], folder
    ticks = route.get('clock_ticks_per_second')
    assert isinstance(ticks, (int, float)) and ticks > 0, folder
    measured = records[1:]
    median = lambda key: statistics.median(r[key] for r in measured)
    result = {'case': str(folder.relative_to(root)), **{k: first[k] for k in IDENTITY},
              'iterations_total': len(records), 'iterations_summarized': len(measured),
              'excluded_warmup_iteration': 0,
              'wall_median_ms': median('wall_seconds')*1000,
              'median_rows_per_second': statistics.median(r['rows']/r['wall_seconds'] for r in measured),
              'client_cpu_median_ms': median('client_cpu_seconds')*1000,
              'client_allocated_bytes_median': median('client_allocated_bytes'),
              'client_allocations_median': median('client_allocations'),
              'server_cpu_scope': route.get('server_scope'),
              'clock_ticks_per_second': ticks,
              'digest': first['digest'], 'validated': True, 'diagnostic_only': True}
    for name, counters in [('server_user_cpu_median_ms', ('user_ticks',)),
                           ('server_system_cpu_median_ms', ('system_ticks',)),
                           ('server_cpu_median_ms', ('user_ticks', 'system_ticks'))]:
        values = [sum(r['server_counters'][k] for k in counters)*1000/ticks
                  for r in measured if all(k in r.get('server_counters', {}) for k in counters)]
        result[name] = statistics.median(values) if len(values) == len(measured) else None
    result['perf_stat'] = perf_counts(folder/'server-stat.csv', len(records))
    result['perf_stat_scope'] = ('Gated operation windows, all iterations including iteration 0; '
                                 'includes instrumentation boundaries; unsupported/missing counts are null.')
    before, after = read_json(folder/'before-ready.json'), read_json(folder/'after.json')
    if first['engine'] == 'redis':
        after = after or {}
        encoding = str(after.get('row_encoding', '')).strip()
        result['sample_row_encoding'] = None if encoding in ('', '(nil)', 'nil') else encoding
        result['sample_row_memory_bytes'] = number(after.get('row_memory_bytes'))
        result['row_sample_scope'] = 'Public benchmark key only; managed physical rows may not be sampled.'
        a, b = hash_counters(before), hash_counters(after)
        result['hash_reads_casewide'] = {
            'scope': 'Whole case before-ready to after; includes untimed setup, readiness, validation '
                     'reads and teardown. NOT phase-only load/read attribution.',
            'before': a, 'after': b,
            'delta': {k: b[k]-a[k] if b[k] >= a[k] else None for k in sorted(a.keys() & b.keys())}}
    else:
        result['postgres_policy_after'] = read_json(folder/'policy-after.json')
    flat = folder/'server-cpu-flat.txt'
    result['server_cpu_flat_report'] = str(flat.relative_to(root)) if flat.exists() else None
    return result


def summarize(root):
    root = Path(root)
    journals = sorted(root.rglob('operations.jsonl'))
    assert journals, f'No diagnostic journals under {root}'
    digests = {}
    cases = [summarize_case(p.parent, root, digests) for p in journals]
    assert all(len(values) == 1 for values in digests.values()), 'Cross-case data digest mismatch'
    result = {'scope': 'Diagnostic cases remain separate, including sampled versus plain. '
                        'Not a replacement for the historical uninstrumented benchmark.',
              'warmup_policy': 'Iteration 0 excluded from medians; included in aggregate gated perf counts.',
              'cases': cases}
    (root/'summary.json').write_text(json.dumps(result, indent=2, allow_nan=False)+'\n')
    fields = list(dict.fromkeys(key for case in cases for key in case))
    with (root/'summary.csv').open('w', newline='') as file:
        writer = csv.DictWriter(file, fieldnames=fields, lineterminator="\n")
        writer.writeheader()
        for case in cases:
            writer.writerow({k: json.dumps(v, sort_keys=True) if isinstance(v, (dict, list)) else v
                             for k, v in case.items()})
    print(f'{len(cases)} separate cases validated; wrote summary.json and summary.csv')
    return result


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('root', type=Path)
    summarize(parser.parse_args().root)
