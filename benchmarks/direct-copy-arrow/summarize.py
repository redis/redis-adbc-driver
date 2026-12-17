#!/usr/bin/env python3
"""Validate result journals and write latency/throughput summaries (no warmups)."""
import argparse, collections, csv, json, pathlib, statistics


def summarize(directory):
    directory = pathlib.Path(directory)
    records = []
    for path in sorted(directory.glob('*-measured.jsonl')):
        records.extend(json.loads(line) for line in path.read_text().splitlines())
    assert records, 'No measurements'
    assert all(t['validated'] and not t['shape_probe'] for t in records)
    digests = collections.defaultdict(set)
    keys = set()
    for t in records:
        key = tuple(t[k] for k in ('host', 'engine', 'rows', 'indexed', 'repeat'))
        assert key not in keys, ('duplicate trial', key)
        keys.add(key)
        digests[t['rows']].add(t['digest'])
        if 'effective_module_limits' in t:
            limits = t['effective_module_limits']
            assert limits['hash-insert-max-rows'] == 4096
            assert limits['bulk-request-max-bytes'] == 8388608
            assert limits['bulk-max-array-values'] == 1048576
    assert all(len(d) == 1 for d in digests.values()), 'cross-engine data mismatch'
    expected_engines = {'postgresql-copy-binary', 'native-pipeline', 'native-tx',
                        'module-typed', 'adbc-live', 'adbc-unmanaged', 'adbc-managed'}
    expected_keys = {(h, e, n, i, r) for h in ('host_a', 'host_b')
                     for e in expected_engines for n in (1000, 10000)
                     for i in (False, True) for r in range(-1, 7)}
    assert keys == expected_keys, 'missing or unexpected campaign cells'
    shapes = []
    for path in sorted(directory.glob('*-redis-shapes.jsonl')):
        shapes.extend(json.loads(line) for line in path.read_text().splitlines())
    assert len(shapes) == 48 and all(t['validated'] and t['shape_probe'] for t in shapes)
    for t in shapes:
        if t['engine'] in ('adbc-live', 'adbc-unmanaged', 'module-typed'):
            batches = [b['rows'] for b in t['load_batches']
                       if b['command'].startswith('ARROW.HSET.TYPED')]
            assert batches == ([1000] if t['rows'] == 1000 else [4096, 4096, 1808]), batches
    for host in ('host_a', 'host_b'):
        for engine in ('redis', 'postgresql'):
            proof = json.loads((directory/(host+'-'+engine+'-route.json')).read_text())
            client = json.loads((directory/(host+'-'+engine+'-client-route.json')).read_text())
            assert proof['proxy_bypassed'] and proof['data_bind_mounted']
            assert client['same_network_namespace_as_server'] and client['env_verified']

    measured = [t for t in records if not t['warmup']]
    groups = collections.defaultdict(list)
    for t in measured:
        for host in ('pooled', t['host']):
            groups[(host, t['rows'], t['indexed'], t['engine'])].append(t)
    summary = []
    for (host, n, indexed, engine), ts in sorted(groups.items()):
        assert len(ts) == (14 if host == 'pooled' else 7), 'incomplete cell'
        row = dict(host=host, rows=n, indexed=indexed, engine=engine, trials=len(ts))
        for stage in ('load', 'read', 'ready'):
            values = [t[stage+'_seconds'] for t in ts]
            q1, _, q3 = statistics.quantiles(values, n=4, method='inclusive')
            row[stage+'_median_ms'] = statistics.median(values)*1000
            row[stage+'_p25_ms'] = q1*1000
            row[stage+'_p75_ms'] = q3*1000
            row[stage+'_median_rows_per_second'] = statistics.median(n/v for v in values)
        summary.append(row)
    engines = {t['engine'] for t in measured}
    assert len(measured) == 392 and len(engines) == 7, 'incomplete campaign'
    (directory/'summary.json').write_text(json.dumps(summary, indent=2)+'\n')
    with (directory/'summary.csv').open('w') as f:
        writer = csv.DictWriter(f, fieldnames=list(summary[0]), lineterminator="\n")
        writer.writeheader(); writer.writerows(summary)
    lines = ['| Rows | Secondary indexes | Path | Load rows/s | Read rows/s | Load ms | Read ms |',
             '| ---: | --- | --- | ---: | ---: | ---: | ---: |']
    for row in summary:
        if row['host'] != 'pooled':
            continue
        lines.append('| {rows:,} | {idx} | {engine} | {load_median_rows_per_second:,.0f} | {read_median_rows_per_second:,.0f} | {load_median_ms:.2f} | {read_median_ms:.2f} |'.format(idx='all' if row['indexed'] else 'none', **row))
    (directory/'table.md').write_text('\n'.join(lines)+'\n')
    print(f'{len(measured)} measured trials validated; {len(records)-len(measured)} warmups excluded; identical cross-engine digests.')
    print('\n'.join(lines))


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('directory')
    summarize(parser.parse_args().directory)
