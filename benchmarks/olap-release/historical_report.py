"""Compare independently audited SF 0.1 runs on separate hosts; retain confounders."""
import argparse
import json
from pathlib import Path

from audit_ec2_results import audit, ENGINES, SUITES


def compare(previous, current):
    audits = {label: audit([root]) for label, root in [('previous', previous), ('current', current)]}
    suites = {}; details = []; differences = {}
    for suite in SUITES:
        directories = [root/suite for root in (previous, current)]
        envs = [json.loads((d/'environment.json').read_text()) for d in directories]
        metadata = [json.loads((d/'metadata.json').read_text()) for d in directories]
        manifests = [(d/'queries.sha256').read_text() for d in directories]
        if manifests[0] != manifests[1]:
            raise ValueError(f'{suite}: executed SQL differs; cannot compare corresponding query timings')
        if envs[0]['source_tables'] != envs[1]['source_tables']:
            raise ValueError(f'{suite}: source table counts differ')
        differences[suite] = {
            'environment': {k: {'previous': envs[0].get(k), 'current': envs[1].get(k)}
                            for k in sorted(set(envs[0]) | set(envs[1])) if envs[0].get(k) != envs[1].get(k)},
            'measurement_profile': {k: {'previous': metadata[0].get(k), 'current': metadata[1].get(k)}
                                    for k in ('client_cpus', 'client_threads', 'client_memory_limit_bytes',
                                              'worker_memory_limit_bytes', 'worker_memory_isolation', 'duckdb_memory_limit',
                                              'route', 'table_mode', 'statement_timeout_seconds', 'numeric_tolerance',
                                              'ordering_validation', 'reference_corrections')
                                    if metadata[0].get(k) != metadata[1].get(k)},
            'source_file_manifests_identical': (directories[0]/'sources.sha256').read_bytes() == (directories[1]/'sources.sha256').read_bytes(),
            'query_manifests_identical': True,
        }
        records = [{r['query']: r for r in (json.loads(line) for line in (d/'queries.jsonl').read_text().splitlines())}
                   for d in directories]
        if set(records[0]) != set(records[1]):
            raise ValueError(f'{suite}: query IDs differ')
        totals = {label: {e: sum(r[e+'_median_seconds'] for r in rows.values()) for e in ENGINES}
                  for label, rows in zip(('previous', 'current'), records)}
        suites[suite] = {'queries': SUITES[suite], **totals,
                         'time_change_percent': {e: (totals['current'][e]/totals['previous'][e]-1)*100 for e in ENGINES},
                         'driver_revisions': [e['driver_source_commit'] for e in envs]}
        reference_matches = {}
        for query in sorted(records[0], key=lambda q: [int(n) for n in q.split('.')]):
            if records[0][query]['rows'] != records[1][query]['rows']:
                raise ValueError(f'{suite} Q{query}: result row counts differ')
            artifact_sets = [{r['sha256'] for r in rows[query]['duckdb_result_artifacts'].values()} for rows in records]
            reference_matches[query] = sorted(artifact_sets[0] & artifact_sets[1])
            for engine in ENGINES:
                a, b = [rows[query][engine+'_median_seconds'] for rows in records]
                details.append({'suite': suite, 'query': query, 'engine': engine, 'previous_seconds': a,
                                'current_seconds': b, 'delta_seconds': b-a, 'time_change_percent': (b/a-1)*100})
        suites[suite]['reference_artifact_sha256_matches'] = reference_matches
        suites[suite]['queries_with_identical_reference_artifact'] = sum(bool(x) for x in reference_matches.values())
    limits = ['Historical comparison on fresh EC2 hosts, not a same-host paired or randomized study.',
              'Three timed samples per query do not establish statistical significance or causality.',
              'Inspect all recorded environment and source-file differences before attributing changes to the dependency.',
              'Each run validates against its own independent reference. Shared reference artifact SHA-256 values establish serialized artifact equality only where recorded; absent matches do not imply a semantic mismatch.',
              'This does not add an exact typed cross-engine comparison; native engine validation retains its numeric tolerances.',
              'Output ordering and exact Arrow physical types are not asserted.']
    result = {'method': 'historical fresh-host comparison', 'limits': limits, 'audits': audits,
              'suites': suites, 'differences': differences, 'queries': details}
    lines = ['# Canonical dependency versus previous run', '', *[f'- {x}' for x in limits], '',
             'Seconds are sums of per-query medians including full result fetch. Positive change means slower.', '',
             '| Suite | Previous Redis | Canonical Redis | Time change |', '|---|---:|---:|---:|']
    for suite, r in suites.items():
        lines.append(f"| {suite} | {r['previous']['redis']:.6f} | {r['current']['redis']:.6f} | {r['time_change_percent']['redis']:+.2f}% |")
    lines += ['', '## All four products', '', '| Suite | Engine | Previous | Canonical run | Time change |', '|---|---|---:|---:|---:|']
    for suite, r in suites.items():
        for e in ENGINES:
            lines.append(f"| {suite} | {e} | {r['previous'][e]:.6f} | {r['current'][e]:.6f} | {r['time_change_percent'][e]:+.2f}% |")
    lines += ['', '## Reference result artifact cross-check', '',
              'Queries with at least one identical complete DuckDB result artifact SHA-256 in the two runs:', '']
    lines += [f"- {suite}: {r['queries_with_identical_reference_artifact']}/{r['queries']}." for suite, r in suites.items()]
    lines += ['', '## Environment and source differences', '', 'All differences are retained in [comparison.json](comparison.json), including exact source revisions, OS, packages, image/resource profiles and source-file manifest equality.', '',
              '## Every per-query timing change', '', '| Suite | Query | Engine | Previous | Current | Time change |', '|---|---|---|---:|---:|---:|']
    lines += [f"| {r['suite']} | {r['query']} | {r['engine']} | {r['previous_seconds']:.6f} | {r['current_seconds']:.6f} | {r['time_change_percent']:+.2f}% |" for r in details]
    return '\n'.join(lines)+'\n', result


if __name__ == '__main__':
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('previous', type=Path);p.add_argument('current', type=Path)
    p.add_argument('--output', type=Path, required=True)
    a = p.parse_args();markdown, result = compare(a.previous, a.current)
    a.output.mkdir(parents=True, exist_ok=True)
    (a.output/'COMPARISON.md').write_text(markdown)
    (a.output/'comparison.json').write_text(json.dumps(result, indent=2)+'\n')
