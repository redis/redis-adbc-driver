"""Audit complete timing matrices and summarize only validated, matched fixtures."""
import argparse
import hashlib
import json
from pathlib import Path
import statistics


def audit(value, engine, supplement=False):
    assert value.get('complete') is True, 'incomplete campaign'
    assert value['engine'] == engine and value['rows'] == 10000 and value['columns'] == 105
    if supplement:
        cells = {(indexed, encoding, method, 128) for indexed in (False, True)
                 for encoding in ('typed', 'preencoded')
                 for method in (('native', 'transaction', 'arrow_ingest', 'packed_hinsert') if engine == 'redis' else ('native',))}
        if engine == 'redis':
            cells |= {(indexed, encoding, 'transaction', size) for indexed in (False, True)
                      for encoding in ('typed', 'preencoded') for size in (1000, 10000)}
    else:
        cells = {(indexed, encoding, 'native', size) for indexed in (False, True)
                 for encoding in ('typed', 'preencoded') for size in (1000, 10000)}
    expected = {(*cell, repeat) for cell in cells for repeat in range(-1, 7)}
    actual = []
    for trial in value['trials']:
        key = (trial['indexed'], trial['encoding'], trial.get('method', 'native'), trial['batch_rows'], trial['repeat'])
        assert trial['validated'] is True and trial['warmup'] == (trial['repeat'] == -1)
        assert 0 < trial['ack_seconds'] <= trial['ready_seconds']
        assert trial['visibility_wait_seconds'] >= 0
        assert abs(trial['ready_seconds'] - trial['ack_seconds'] - trial['visibility_wait_seconds']) < 1e-7
        actual.append(key)
    assert len(actual) == len(set(actual)), 'duplicate trial'
    assert set(actual) == expected, 'missing or extra trial'
    return value



def fixture_hash(values):
    hashes = {value['fixture_sha256'] for value in values}
    assert len(hashes) == 1, 'different fixtures'
    return hashes.pop()


def samples(value, indexed, encoding, method, batch):
    return [r for r in value['trials'] if r['repeat'] >= 0 and r['indexed'] == indexed
            and r['encoding'] == encoding and r.get('method', 'native') == method and r['batch_rows'] == batch]


def median(value, indexed, encoding, method, batch, key='ready_seconds'):
    values = [r[key] for r in samples(value, indexed, encoding, method, batch)]
    assert len(values) == 7
    return statistics.median(values)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('directory', type=Path)
    args = parser.parse_args()
    root = args.directory
    data = {}
    for engine in ('redis', 'postgresql'):
        for campaign in ('baseline', 'supplement'):
            path = root / engine / (campaign + '.json')
            value = audit(json.loads(path.read_text()), engine, campaign == 'supplement')
            source = root / engine / campaign / ('supplement.py' if campaign == 'supplement' else 'benchmark.py')
            if not source.exists() and campaign == 'baseline':
                source = root / engine / 'harness/benchmark.py'
            assert hashlib.sha256(source.read_bytes()).hexdigest() == value['source_sha256'], 'source hash mismatch'
            if campaign == 'supplement':
                native_source = root / engine / 'supplement/benchmark.py'
                assert hashlib.sha256(native_source.read_bytes()).hexdigest() == value['native_source_sha256'], 'native source hash mismatch'
            data[(engine, campaign)] = value
    summary = {'fixture_sha256': fixture_hash(data.values()), 'rows_per_trial': 10000, 'columns': 105,
               'total_trials': sum(len(v['trials']) for v in data.values()),
               'warmups': sum(r['warmup'] for v in data.values() for r in v['trials']), 'cells': []}
    for (engine, campaign), value in data.items():
        cells = sorted({(r['indexed'], r['encoding'], r.get('method', 'native'), r['batch_rows']) for r in value['trials']})
        for indexed, encoding, method, batch in cells:
            measured = samples(value, indexed, encoding, method, batch)
            values = sorted(r['ready_seconds'] for r in measured)
            summary['cells'].append({'engine': engine, 'campaign': campaign, 'indexed': indexed,
                'encoding': encoding, 'method': method, 'batch_rows': batch, 'n': len(values),
                'median_ready_seconds': statistics.median(values), 'min_ready_seconds': min(values),
                'max_ready_seconds': max(values), 'median_ack_seconds': statistics.median(r['ack_seconds'] for r in measured)})
    summary['measured_trials'] = summary['total_trials'] - summary['warmups']
    (root / 'summary.json').write_text(json.dumps(summary, indent=2) + '\n')
    pg = data[('postgresql', 'supplement')]
    redis = data[('redis', 'supplement')]
    lines = ['# Matched native ingestion comparison — December 14, 2026', '',
             '10,000 rows × 105 columns; seven measured trials per cell after one warmup. '
             'The primary table uses 128 rows per transaction/command group on both engines. '
             'Values below are median seconds through durable acknowledgment and index readiness. '
             'Client conversion is included. Setup, connection startup and full validation are excluded.', '',
             '| Path, 128 rows/group | No secondary indexes | All fields indexed before load |',
             '|---|---:|---:|']
    cases = [('PostgreSQL COPY', pg, 'native'), ('Redis HSET pipeline', redis, 'native'),
             ('Redis HSET MULTI/EXEC', redis, 'transaction'), ('Redis ARROW.HINSERT', redis, 'packed_hinsert'),
             ('Redis ARROW.INGEST HASH', redis, 'arrow_ingest')]
    for label, value, method in cases:
        lines.append(f'| {label} | {median(value, False, "typed", method, 128):.3f} | {median(value, True, "typed", method, 128):.3f} |')
    lines += ['', 'PostgreSQL retains its primary-key index in the first column of results; '
              'Redis retains its key dictionary. The indexed control uses PostgreSQL B-trees and Redis '
              'Search NUMERIC/TAG indexes on the same fields. These are comparable query capabilities, '
              'with different physical structures and error/rollback semantics.', '',
              '## Preencoded control', '',
              'Row payloads are prepared before timing on both sides. Redis data-command RESP framing is also prebuilt; '
              'psycopg still constructs COPY/control protocol messages. These diagnose client encoding, not engine-only time. '
              'The same indexes, durable policy and full validation apply.', '',
              '| Path, 128 rows/group | No secondary indexes | All fields indexed before load |',
              '|---|---:|---:|']
    for label, value, method in cases:
        lines.append(f'| {label} | {median(value, False, "preencoded", method, 128):.3f} | {median(value, True, "preencoded", method, 128):.3f} |')
    lines += ['', '## Batch sizes', '',
              '| Path | Rows/group | No secondary indexes, typed (s) | Indexed, typed (s) |',
              '|---|---:|---:|---:|']
    for size in (1000, 10000):
        for engine, method, label in (('postgresql', 'native', 'COPY'), ('redis', 'native', 'HSET pipeline'), ('redis', 'transaction', 'HSET MULTI/EXEC')):
            value = data[(engine, 'supplement' if method == 'transaction' else 'baseline')]
            lines.append(f'| {label} | {size:,} | {median(value, False, "typed", method, size):.3f} | {median(value, True, "typed", method, size):.3f} |')
    lines += ['', 'The 1,000/10,000-row COPY and plain HSET controls are the earlier frozen baseline. '
              'MULTI/EXEC and the 128-row comparisons are supplemental runs after loading the module. '
              'The 128-row table compares paths in the same supplemental server configuration.', '',
              '## Evidence and limits', '',
              f'- {summary["total_trials"]} complete validated trials: {summary["measured_trials"]} measured and {summary["warmups"]} warmups. All cells and exact samples are in [summary.json](summary.json).',
              '- Two task-exclusive m7g.2xlarge hosts with matched CPU, memory, encrypted gp3 storage and verified TLS transport. See [infrastructure](infrastructure.json) and the [methodology](../../README.md).',
              '- PostgreSQL logged tables use fsync/synchronous_commit/full_page_writes; Redis Software RAM uses AOF every write, one primary/no replica, and verified active 4× QPF.',
              '- The [COPY execution analysis](../../postgresql-copy-execution.md) and separate WAL/syscall diagnostics explain batch boundaries without using profiled timings as benchmark medians.',
              '- The [guarded Arrow experiment](../../prototypes/README.md) passed its safety checks but was 6.6% slower in the isolated staged-write phase. Its patches are archived; production source is unchanged from the pulled main revisions.',
              '- This is one client, one primary and one wide, non-NULL fixture. Native transaction rollback, source collision behavior, index implementation and managed publication guarantees differ. No universal throughput or statistical-significance claim is made.', '']
    lines += ['', '## Execution and recovery evidence', '',
              'Redis already exposes batch execution through `MULTI`/`EXEC` (`pipeline(transaction=True)` in redis-py). '
              'Commands execute atomically; runtime errors do not roll back earlier successful commands. '
              'Durability here comes from verified AOF every write.', '',
              'Separate syscall tracing observed 1,521 fdatasync calls for plain HSET pipelining, '
              '10 for MULTI/EXEC at 1,000 rows/group, one at 10,000 rows/group, and 79 for HINSERT at 128. '
              'These are diagnostic observations affected by tracing and event-loop scheduling, not timing samples.', '',
              'The exploratory hash-layout probe improved HINSERT median preencoded time by 27–32% '
              'when replacing listpacks with hashtables, at approximately 3.3× representative per-HASH memory. '
              'It used three measured trials per cell; the original threshold was restored. '
              'See [execution analysis](../../postgresql-copy-execution.md) for scope and wire-size measurements.', '',
              'The original README run disabled Redis persistence and used different index coverage. '
              'This campaign is a new matched comparison; these results do not establish a speedup against that historical run.', '',
              'Public JSON retains timings and benchmark-relevant configuration. Nonessential internal Search flags '
              'are omitted; unredacted operational evidence remains private. Frozen per-engine harnesses record '
              'the exact executed sources, including the corrected Redis-only supplemental reporting variable.']
    for engine in ('redis', 'postgresql'):
        recovery = root / engine / 'recovery.json'
        if recovery.exists():
            value = json.loads(recovery.read_text())
            assert value['complete'] and value['all_values_validated']
            lines += ['', f'{engine}: acknowledged 10,000 × 105 values validated after SIGKILL/container restart. '
                      'This checks process recovery, not VM/storage/zone loss. '
                      f'[Recovery evidence]({engine}/recovery.json).']
    cleanup = root / 'cleanup.json'
    if cleanup.exists():
        value = json.loads(cleanup.read_text())
        assert value['instances_terminated'] == 2 and value['root_volumes_deleted'] == 2
        lines += ['', 'Both owned instances were terminated and both root volumes and primary network interfaces '
                  'were confirmed deleted. Existing shared infrastructure was left unchanged. '
                  f'Estimated instance compute cost: ${value["estimated_instance_compute_usd"]:.2f}; '
                  'storage and applicable taxes are additional. This is an estimate, not an invoice. '
                  '[Cleanup and cost evidence](cleanup.json).']
    (root / 'README.md').write_text('\n'.join(lines))
    print(f'Audited {summary["total_trials"]} trials and wrote summary/report.')


if __name__ == '__main__':
    main()
