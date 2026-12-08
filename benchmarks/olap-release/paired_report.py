"""Compare two complete four-engine SF 0.1 passes on identical source fixtures."""
import argparse
import json
from pathlib import Path


SUITES = {'ssb': 13, 'tpch': 22, 'tpcds': 99}


def select_suites(names=None):
    selected = tuple(SUITES) if names is None else tuple(names)
    if not selected or len(set(selected)) != len(selected) or any(name not in SUITES for name in selected):
        raise ValueError('select one or more distinct known suites: ssb, tpch, tpcds')
    return selected


def compare(before, after, suite_names=None):
    suites = {}
    details = []
    q1 = []
    for suite in select_suites(suite_names):
        count = SUITES[suite]
        if (before/suite/'sources.sha256').read_bytes() != (after/suite/'sources.sha256').read_bytes():
            raise ValueError(f'{suite}: source file hashes differ')
        if (before/suite/'queries.sha256').read_bytes() != (after/suite/'queries.sha256').read_bytes():
            raise ValueError(f'{suite}: executed query SQL hashes differ')
        envs = [json.loads((p/suite/'environment.json').read_text()) for p in (before, after)]
        for key in ['host', 'servers', 'source_tables', 'packages', 'harness_file_sha256']:
            if envs[0][key] != envs[1][key]:
                raise ValueError(f'{suite}: environment {key} differs')
        metadata = [json.loads((p/suite/'metadata.json').read_text()) for p in (before, after)]
        if any(str(m['scale_factor']) != '0.1' or m['warmups'] != 1 or m['repeats'] != 3 for m in metadata):
            raise ValueError(f'{suite}: expected SF 0.1 and one warm-up/three timed runs')
        for key in ['client_cpus', 'client_threads', 'client_memory_limit_bytes', 'worker_memory_limit_bytes',
                    'worker_memory_isolation', 'duckdb_memory_limit', 'route', 'table_mode',
                    'statement_timeout_seconds', 'numeric_tolerance', 'ordering_validation', 'reference_corrections']:
            if metadata[0][key] != metadata[1][key]:
                raise ValueError(f'{suite}: measurement profile {key} differs')
        passes = []
        for root in [before, after]:
            rows = [json.loads(line) for line in (root/suite/'queries.jsonl').read_text().splitlines()]
            indexed = {row['query']: row for row in rows}
            if len(rows) != count or len(indexed) != count:
                raise ValueError(f'{suite}: incomplete or duplicate queries')
            for row in rows:
                for engine in ['redis', 'duckdb', 'postgresql', 'clickhouse']:
                    if row[engine+'_status'] != 'ok' or row[engine+'_validated_executions'] != 4 or len(row[engine+'_seconds']) != 3:
                        raise ValueError(f'{suite}: incomplete execution/validation')
            passes.append(indexed)
        if set(passes[0]) != set(passes[1]):
            raise ValueError(f'{suite}: query IDs differ')
        totals = [{engine: sum(row[engine+'_median_seconds'] for row in records.values())
                   for engine in ['redis', 'duckdb', 'postgresql', 'clickhouse']} for records in passes]
        suites[suite] = {'queries': count, 'before_seconds': totals[0], 'after_seconds': totals[1],
                         'redis_speedup': totals[0]['redis']/totals[1]['redis'],
                         'driver_revisions': [env['driver_source_commit'] for env in envs]}
        for query in sorted(passes[0], key=lambda q: [int(n) for n in q.split('.')]):
            a, b = [records[query]['redis_median_seconds'] for records in passes]
            details.append({'suite': suite, 'query': query, 'before_seconds': a, 'after_seconds': b,
                            'speedup': a/b, 'delta_seconds': b-a})
        if suite == 'tpch':
            for records in passes:
                row = records['1']
                d = row['redis_warmup_execution_diagnostics']
                q1.append({'median_seconds': row['redis_median_seconds'],
                           'warmup_allocated_bytes': d['process_allocated_bytes_during_execute'],
                           'warmup_redis_commands': d['redis_commands'],
                           'warmup_resp_read_bytes': d['connection_read_bytes'],
                           'warmup_resp_written_bytes': d['connection_written_bytes'],
                           'warmup_returned_partial_tuples': d['aggregate_metrics']['returned_tuples'],
                           'warmup_represented_rows': d['aggregate_metrics']['represented_rows']})
    lines = ['# Paired SF 0.1 driver results', '',
             'Sums of per-query medians (seconds); one warm-up and three fully fetched timed runs per query/engine.',
             'All four outputs per query/engine validated in both passes. Source/query hashes and saved engine profiles match.',
             'Baseline ran first on each host; this is one ordered pair, not a randomized statistical study.', '',
             '| Suite | Baseline Redis | Changed Redis | Speedup |', '|---|---:|---:|---:|']
    for name, item in suites.items():
        lines.append(f"| {name} | {item['before_seconds']['redis']:.6f} | {item['after_seconds']['redis']:.6f} | {item['redis_speedup']:.2f}x |")
    lines += ['', '## Per-query Redis medians', '', '| Suite | Query | Baseline | Changed | Speedup |', '|---|---|---:|---:|---:|']
    lines += [f"| {r['suite']} | {r['query']} | {r['before_seconds']:.6f} | {r['after_seconds']:.6f} | {r['speedup']:.2f}x |" for r in details]
    return '\n'.join(lines)+'\n', {'suites': suites, 'queries': details,
                                  'tpch_q1': {'before': q1[0], 'after': q1[1]} if q1 else None}


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('before', type=Path)
    parser.add_argument('after', type=Path)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--suites', nargs='+', choices=tuple(SUITES), help='explicitly compare only these complete suites')
    args = parser.parse_args()
    markdown, data = compare(args.before, args.after, suite_names=args.suites)
    args.output.mkdir(parents=True, exist_ok=True)
    (args.output/'COMPARISON.md').write_text(markdown)
    (args.output/'comparison.json').write_text(json.dumps(data, indent=2)+'\n')
