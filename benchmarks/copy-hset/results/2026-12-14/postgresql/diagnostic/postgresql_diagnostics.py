"""Separate COPY/WAL diagnostic. Never mix these samples with benchmark medians."""
import argparse
import json
from pathlib import Path
import time

import benchmark as b


def io_stats(c):
    c.execute('SELECT pg_stat_clear_snapshot()')
    rows = c.execute("SELECT to_jsonb(s) FROM pg_stat_io s WHERE object='wal'").fetchall()
    return {key: sum(float(row[0].get(key) or 0) for row in rows)
            for key in ('writes', 'write_time', 'fsyncs', 'fsync_time')}


def main():
    import psycopg
    parser = argparse.ArgumentParser()
    parser.add_argument('--config', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    cfg = json.loads(args.config.read_text())
    options = dict(host='localhost', port=5432, user='postgres', password=cfg['password'],
                   sslmode='verify-full', sslrootcert=cfg['ca'], autocommit=True)
    with psycopg.connect(**options) as observer:
        observer.execute('CREATE EXTENSION IF NOT EXISTS pg_walinspect')
        observer.execute('DROP TABLE IF EXISTS ' + b.TABLE)
        target = b.PostgreSQLTarget(cfg)
        source = b.dataset(10000)
        result = {'scope': 'Separate diagnostic, one run per case; WAL inspection and stats sampling excluded from ingestion clock',
                  'fixture_sha256': b.digest_rows(source), 'preflight': target.gate(), 'cases': []}
        for indexed in (False, True):
            for batch_rows in (1, 128, 1000, 10000):
                target.setup(indexed)
                prepared = [b.copy_text(source[start:start + batch_rows]) for start in range(0, len(source), batch_rows)]
                target.c.execute('SELECT pg_stat_force_next_flush()')
                before = io_stats(observer)
                start_lsn = observer.execute('SELECT pg_current_wal_insert_lsn()').fetchone()[0]
                start = time.perf_counter()
                target.ingest(source, batch_rows, 'preencoded', prepared)
                elapsed = time.perf_counter() - start
                end_lsn = observer.execute('SELECT pg_current_wal_flush_lsn()').fetchone()[0]
                target.c.execute('SELECT pg_stat_force_next_flush()')
                after = io_stats(observer)
                records = observer.execute('''SELECT resource_manager, record_type, count(*),
                    sum(record_length), sum(fpi_length) FROM pg_get_wal_records_info(%s,%s)
                    GROUP BY 1,2 ORDER BY 1,2''', (start_lsn, end_lsn)).fetchall()
                target.validate(source)
                result['cases'].append({'indexed': indexed, 'batch_rows': batch_rows, 'rows': len(source),
                    'seconds': elapsed, 'commits_requested': (len(source) + batch_rows - 1) // batch_rows,
                    'wal_io_delta': {key: after[key] - before[key] for key in before},
                    'wal_records': [{'resource_manager': r[0], 'record_type': r[1], 'count': r[2],
                                      'record_bytes': int(r[3]), 'full_page_image_bytes': int(r[4])} for r in records],
                    'validated': True})
                b.save(args.output, result)
                print(json.dumps({key: value for key, value in result['cases'][-1].items() if key != 'wal_records'}), flush=True)
        result['complete'] = True
        b.save(args.output, result)


if __name__ == '__main__':
    main()
