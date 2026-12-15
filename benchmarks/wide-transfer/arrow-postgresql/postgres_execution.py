"""Collect untimed PostgreSQL scan/serialization diagnostics after full exports."""
import argparse
from collections import Counter
import json
from pathlib import Path
import statistics
from urllib.parse import quote

import adbc_driver_postgresql.dbapi as postgres
import pyarrow as pa


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('root', type=Path)
    args = parser.parse_args()
    root = args.root
    cfg = json.loads((root / 'config.json').read_text())
    results = json.loads((root / 'work/results.json').read_text())
    assert results['status'] == 'complete', 'Diagnostics must run after accepted timing'
    schema = pa.ipc.open_file(str(root / 'work/source-private.arrow')).schema
    sql = 'SELECT ' + ','.join('"' + n + '"' for n in schema.names) + ' FROM bench.wide'
    uri = 'postgresql://postgres:' + quote(cfg['credentials']['postgresql'], safe='') + '@localhost:5432/postgres'
    out = {'query': sql, 'timed_export_results_unchanged': True, 'plans': []}
    with postgres.connect(uri, autocommit=True) as conn, conn.cursor() as cur:
        cur.adbc_statement.set_options(**{'adbc.postgresql.use_copy': False})
        cur.execute('SET track_io_timing = on')
        for repeat in range(-1, 3):
            for mode in (('NONE', 'BINARY') if repeat % 2 else ('BINARY', 'NONE')):
                cur.execute('EXPLAIN (ANALYZE, BUFFERS, SETTINGS, SUMMARY, SERIALIZE ' + mode + ', FORMAT JSON) ' + sql)
                raw = cur.fetchone()[0]
                plan = json.loads(raw) if isinstance(raw, str) else raw
                out['plans'].append({'repeat': repeat, 'warmup': repeat < 0, 'serialization': mode, 'explain': plan})
        cur.execute("SELECT name,setting,unit FROM pg_settings WHERE name IN ('server_version','shared_buffers','work_mem','max_parallel_workers_per_gather','max_parallel_workers','jit','block_size','default_table_access_method','seq_page_cost','random_page_cost','min_parallel_table_scan_size','track_io_timing') ORDER BY name")
        out['settings'] = [{'name': n, 'setting': s, 'unit': u} for n, s, u in cur.fetchall()]
        cur.execute("SELECT c.relpages,c.reltuples::bigint,pg_relation_size(c.oid),pg_table_size(c.oid),pg_total_relation_size(c.oid),(SELECT count(*) FROM pg_index i WHERE i.indrelid=c.oid) FROM pg_class c WHERE c.oid='bench.wide'::regclass")
        row = cur.fetchone()
        out['table'] = dict(zip(['heap_pages', 'estimated_rows', 'heap_bytes', 'table_bytes', 'total_bytes', 'index_count'], row))
        cur.execute("SELECT format_type(atttypid,atttypmod),attlen,attbyval,attstorage FROM pg_attribute WHERE attrelid='bench.wide'::regclass AND attnum>0 AND NOT attisdropped ORDER BY attnum")
        out['column_storage'] = [{'sql_type': t, 'length': n, 'by_value': b, 'storage': s} for t, n, b, s in cur.fetchall()]
    out['median_execution_ms'] = {mode: statistics.median(p['explain'][0]['Execution Time'] for p in out['plans'] if not p['warmup'] and p['serialization'] == mode) for mode in ['NONE', 'BINARY']}
    out['logical_type_counts'] = dict(Counter(str(f.type) for f in schema))
    (root / 'work/postgres-execution.json').write_text(json.dumps(out, indent=2) + '\n')
    print(json.dumps({'status': 'complete', 'median_execution_ms': out['median_execution_ms'], 'table': out['table']}))


if __name__ == '__main__':
    main()
