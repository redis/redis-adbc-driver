"""Render four-engine SF 0.1 evidence without ranking failed queries."""
import argparse
import collections
import json
from pathlib import Path

ENGINES = ('duckdb', 'redis', 'postgresql', 'clickhouse')
LABELS = ('DuckDB', 'Redis ADBC', 'PostgreSQL ADBC', 'ClickHouse Arrow')


def key(record):
    return tuple(int(x) for x in record['query'].split('.'))


def report(root):
    lines = ['# SF 0.1 comparison results', '',
             'Informal benchmark-derived workloads; not audited TPC results. ',
             'Times include complete fetch and Python row materialization. Each median ',
             'uses three timed runs after one warm-up. Every execution is validated ',
             'against the DuckDB warm-up as a row multiset, retaining duplicates and NULLs. ',
             'Ordering and exact Arrow type identity are not validated. ',
             'See [methodology](README.md) for resources, dialects and limitations.', '']
    summary = {}
    for suite in ('ssb', 'tpch', 'tpcds'):
        path = root / suite / 'queries.jsonl'
        if not path.exists():
            lines.extend([f'## {suite.upper()}', '', 'No query records available.', ''])
            continue
        records = sorted([json.loads(x) for x in path.read_text().splitlines()], key=key)
        if len({r['query'] for r in records}) != len(records):
            raise ValueError('duplicate query records')
        counts = {e: dict(collections.Counter(r.get(e+'_status', 'missing') for r in records)) for e in ENGINES}
        common = [r for r in records if all(r.get(e+'_status') == 'ok' for e in ENGINES)]
        totals = {e: sum(r[e+'_median_seconds'] for r in common) for e in ENGINES}
        summary[suite] = {'queries': len(records), 'statuses': counts, 'common_validated_queries': len(common),
                          'common_sum_of_query_medians_seconds': totals}
        lines.extend([f'## {suite.upper()}', '', f'{len(records)} query records; {len(common)} validated on all four engines.', '',
                      '| Engine | Validated | Other outcomes | Sum of medians, common queries (s) |',
                      '|---|---:|---|---:|'])
        for e, label in zip(ENGINES, LABELS):
            other = ', '.join(f'{n} {s}' for s, n in counts[e].items() if s != 'ok') or 'None'
            lines.append(f'| {label} | {counts[e].get("ok", 0)}/{len(records)} | {other} | {totals[e]:.6f} |')
        lines.extend(['', 'The sum above uses only queries validated on **all four** engines; it is not suite wall time.', '',
                      '| Query | Rows | DuckDB (ms) | Redis ADBC (ms) | PostgreSQL ADBC (ms) | ClickHouse Arrow (ms) |',
                      '|---|---:|---:|---:|---:|---:|'])
        for r in records:
            values = [f'{r[e+"_median_seconds"]*1000:.3f}' if r.get(e+'_status') == 'ok'
                      else r.get(e+'_status', 'missing') for e in ENGINES]
            lines.append(f'| Q{r["query"]} | {r.get("rows", "")} | '+ ' | '.join(values) + ' |')
        lines.append('')
        failures = [(r, e) for r in records for e in ENGINES if r.get(e+'_status') != 'ok']
        if failures:
            lines.extend(['### Nonpassing records', ''])
            for r, e in failures:
                error = str(r.get(e+'_error', 'No validated result')).replace('\n', ' ').replace('`', "'")
                lines.append(f'- Q{r["query"]}, {e}: **{r.get(e+"_status", "missing")}**. {error[:500]}')
            lines.append('')
    return '\n'.join(line.rstrip() for line in lines).rstrip(), summary


if __name__ == '__main__':
    p = argparse.ArgumentParser()
    p.add_argument('--input', type=Path, required=True)
    args = p.parse_args()
    markdown, summary = report(args.input)
    (args.input / 'RESULTS.md').write_text(markdown + '\n')
    (args.input / 'summary.json').write_text(json.dumps(summary, indent=2) + '\n')
