"""Matched full-process wide exports on exclusively owned EC2 fixtures.

Private configuration and Arrow files stay outside Git. No failed trial is
retried. Both clients use ADBC, identical SQL and 4,096-row output IPC batches.
"""
import argparse
import concurrent.futures
import datetime as dt
import hashlib
import importlib.metadata
import inspect
import json
import multiprocessing
import os
from pathlib import Path
import platform
import statistics
import sys
import time
from urllib.parse import quote

import adbc_driver_manager.dbapi as adbc
import adbc_driver_postgresql.dbapi as postgres
import pyarrow as pa
import requests
import redis
import urllib3

urllib3.disable_warnings(urllib3.exceptions.InsecureRequestWarning)
# Reuse the exact December 8 deterministic 100K x 105 fixture generator.
REPO = Path(os.environ['WIDE_REPO'])
sys.path.insert(0, str(REPO / 'benchmarks/table-modes'))
from slide4_live import make_source
import run as base

ENGINES = ('redis_arrow', 'postgresql')


def digest(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def connect(engine, cfg):
    if engine == 'redis_arrow':
        return adbc.connect(driver=cfg['driver'], autocommit=True, db_kwargs={
            'uri': cfg['redis_uri'], 'adbc.redis.backend': 'arrow',
            'adbc.redis.stream_batch_rows': '4096',
            'adbc.redis.aggregate_pushdown': 'none',
            'adbc.redis.telemetry.enabled': 'false'})
    return postgres.connect(cfg['postgres_uri'], autocommit=True)


def gate(cfg):
    reply = requests.get('https://localhost:9443/v1/bdbs/1?fields=status,bigstore,query_performance_factor,search,sched_policy,conns,eviction_policy,memory_size,shards_count,tls_mode,version',
                         auth=('admin@example.com', cfg['admin']), verify=False, timeout=30)
    reply.raise_for_status()
    r = reply.json()
    assert r['status'] == 'active' and not r.get('bigstore')
    assert r['query_performance_factor']['active']
    assert r['query_performance_factor']['scaling_factor'] == 4
    assert r['search']['search-workers'] == 6
    assert r['sched_policy'] == 'mnp' and r['conns'] == 32
    assert r['eviction_policy'] == 'noeviction' and r['memory_size'] == 4294967296
    assert r['shards_count'] == 1 and r['tls_mode'] == 'enabled'
    with redis.Redis.from_url(cfg['redis_uri'], ssl_ca_certs=os.environ['SSL_CERT_FILE'],
                             protocol=3) as client:
        assert client.ping()
        assert client.execute_command('HELLO', 3)[b'proto'] == 3
        modules = client.execute_command('MODULE', 'LIST')
        names = [m[b'name'].decode() for m in modules]
        assert 'arrow' in names and 'search' in names
    return {'distribution': 'Redis Software', 'mode': 'RAM', 'redis_version': r['version'],
            'qpf_active': True, 'qpf_scaling_factor': 4, 'search_workers': 6,
            'routing': 'mnp', 'connections': 32, 'shards': 1,
            'database_memory_bytes': r['memory_size'], 'eviction_policy': 'noeviction',
            'tls': True, 'resp': 3, 'modules': names}


def worker(engine, cfg, output):
    # This full source read matches the historical wide-scan worker boundary.
    schema = pa.ipc.open_file(cfg['source']).read_all().schema
    sql = 'SELECT ' + ','.join('"' + n + '"' for n in schema.names) + ' FROM bench.wide'
    rows = batches = 0
    first = None
    with connect(engine, cfg) as conn, conn.cursor() as cur:
        if engine == 'postgresql':
            cur.adbc_statement.set_options(**{'adbc.postgresql.use_copy': True,
                                              'adbc.postgresql.batch_size_hint_bytes': 4 * 1024 * 1024})
        query_start = time.perf_counter()
        cur.execute(sql)
        with pa.OSFile(output, 'wb') as sink, pa.ipc.new_stream(sink, schema) as writer:
            for batch in cur.fetch_record_batch():
                assert batch.schema.equals(schema, check_metadata=False), (batch.schema, schema)
                # PostgreSQL chooses its own wire pages; normalize output for both.
                for offset in range(0, batch.num_rows, 4096):
                    chunk = batch.slice(offset, 4096)
                    writer.write_batch(pa.RecordBatch.from_arrays(chunk.columns, schema=schema))
                    rows += chunk.num_rows
                    batches += 1
                    if first is None:
                        first = time.perf_counter()
        fetch_seconds = time.perf_counter() - query_start
        metrics = None
        if engine == 'redis_arrow':
            raw_metrics = json.loads(cur.adbc_statement.get_option('adbc.redis.arrow_scan_metrics'))
            metrics = {key: raw_metrics[key] for key in
                       ['rows', 'ipc_bytes', 'request_ns', 'decode_ns', 'wire_batches', 'columnar_pages', 'hmget_pages', 'hgetall_pages']}
            metrics.update({key: raw_metrics.get(key, 0) for key in ['segment_project_pages', 'segment_project_rows']})
        if engine == 'redis_arrow':
            assert metrics['rows'] == 100000 and metrics['ipc_bytes'] > 0
            assert metrics['wire_batches'] > 0 and metrics['hmget_pages'] + metrics['hgetall_pages'] + metrics['segment_project_pages'] > 0, metrics
    assert rows == 100000 and first is not None
    return {'rows': rows, 'output_batches': batches, 'first_batch_at': first,
            'execute_fetch_ipc_seconds': fetch_seconds, 'arrow_metrics': metrics,
            'ipc_file_bytes': Path(output).stat().st_size}


def setup(cfg, expected):
    for engine in ENGINES:
        with connect(engine, cfg) as conn, conn.cursor() as cur:
            cur.execute('CREATE SCHEMA bench')
            if engine == 'postgresql':
                cur.execute('CREATE TABLE bench.wide (' + ','.join(
                    '"' + f.name + '" ' + base.sql_type(f) for f in expected.schema) + ')')
                for batch in expected.to_batches(max_chunksize=10000):
                    assert cur.adbc_ingest('wide', batch, mode='append', db_schema_name='bench') == batch.num_rows
                cur.execute('ANALYZE bench.wide')
                cur.execute('CHECKPOINT')
            else:
                assert cur.adbc_ingest('wide', expected, mode='create', db_schema_name='bench') == 100000


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('root', type=Path)
    parser.add_argument('--read-only', action='store_true', help='Reuse the complete immutable fixture without loading')
    parser.add_argument('--library', type=Path)
    parser.add_argument('--result-file', default='results.json')
    args = parser.parse_args()
    root = args.root
    private = json.loads((root / 'config.json').read_text())
    work = root / 'work'
    work.mkdir(exist_ok=True)
    assert Path(args.result_file).name == args.result_file
    result_path = work / args.result_file
    assert not result_path.exists(), 'Refusing to overwrite a campaign'
    cfg = {'driver': str(args.library or REPO / 'go/build/libadbc_driver_redis.so'),
           'source': str(work / 'source-private.arrow'),
           'redis_uri': 'rediss://default:' + quote(private['credentials']['redis'], safe='') + '@localhost:12000/0?protocol=3',
           'postgres_uri': 'postgresql://postgres:' + quote(private['credentials']['postgresql'], safe='') + '@localhost:5432/postgres',
           'admin': private['credentials']['admin']}
    result = {'status': 'preparing', 'started_utc': dt.datetime.now(dt.timezone.utc).isoformat(),
              'driver_revision': private['driver_revision'], 'module_revision': private['arrow_scan']['module_revision'],
              'driver_sha256': digest(cfg['driver']),
              'module_sha256': digest(root / 'arrow-build/redis_arrow.so'),
              'module_patch_sha256': digest(root / 'module.patch') if (root / 'module.patch').exists() else None,
              'harness_sha256': digest(__file__),
              'worker_sha256': hashlib.sha256(inspect.getsource(worker).encode()).hexdigest(),
              'read_only_fixture_reuse': args.read_only,
              'driver_patch_sha256': digest(root / 'driver.patch') if args.library else None, 'generator_sha256': digest(REPO / 'benchmarks/table-modes/slide4_live.py'),
              'host': {'instance_type': 'm7g.2xlarge', 'os': platform.platform(), 'architecture': platform.machine(),
                       'client_cpus': '4-7', 'server_cpus': '0-3', 'client_memory_bytes': 4294967296,
                       'network': 'Linux client in Redis Software network namespace; PostgreSQL shares namespace',
                       'redis_tls': True, 'postgresql_tls': False},
              'packages': {n: importlib.metadata.version(n) for n in ['pyarrow', 'adbc-driver-manager', 'adbc-driver-postgresql', 'redis', 'hiredis', 'requests']},
              'timing': 'Fresh spawned worker startup/imports, source schema read, connection, execute, full Arrow fetch, IPC file output and worker shutdown. Loading and validation excluded.',
              'warmups_per_engine': 1, 'measured_trials_per_engine': 6, 'trials': []}
    def save():
        result_path.write_text(json.dumps(result, indent=2) + '\n')
    save()
    try:
        result['preflight'] = gate(cfg)
        if not args.read_only:
            make_source(cfg['source'])
        expected = pa.ipc.open_file(cfg['source']).read_all()
        assert expected.shape == (100000, 105)
        result['fixture'] = {'rows': 100000, 'columns': 105, 'arrow_bytes': expected.nbytes,
                             'source_sha256': digest(cfg['source']), 'schema': str(expected.schema)}
        if not args.read_only:
            setup(cfg, expected)
        result['status'] = 'running'
        save()
        expected = expected.sort_by([('id', 'ascending')]).combine_chunks()
        for repeat in range(-1, 6):
            order = ENGINES if repeat % 2 else tuple(reversed(ENGINES))
            for engine in order:
                gate(cfg)
                output = str(work / 'result-private.arrow')
                start = time.perf_counter()
                with concurrent.futures.ProcessPoolExecutor(1, mp_context=multiprocessing.get_context('spawn')) as pool:
                    measured = pool.submit(worker, engine, cfg, output).result()
                seconds = time.perf_counter() - start
                actual = pa.ipc.open_stream(output).read_all()
                assert actual.schema.equals(expected.schema, check_metadata=False)
                assert actual.sort_by([('id', 'ascending')]).combine_chunks().equals(expected, check_metadata=False)
                if engine == 'redis_arrow':
                    assert actual.combine_chunks().equals(expected, check_metadata=False), 'insertion order changed'
                first = measured.pop('first_batch_at') - start
                result['trials'].append({'engine': engine, 'repeat': repeat, 'warmup': repeat < 0,
                                         'seconds': seconds, 'first_batch_seconds': first,
                                         'validated': True, 'insertion_order_validated': engine == 'redis_arrow', **measured})
                save()
                print(engine, repeat, round(seconds, 6), 'validated', flush=True)
                Path(output).unlink()
        result['postflight'] = gate(cfg)
        with connect('postgresql', cfg) as conn, conn.cursor() as cur:
            cur.adbc_statement.set_options(**{'adbc.postgresql.use_copy': False})
            cur.execute('SELECT version()')
            result['postgresql_version'] = cur.fetchone()[0]
            cur.execute('SHOW shared_buffers')
            result['postgresql_shared_buffers'] = cur.fetchone()[0]
            cur.execute('EXPLAIN SELECT * FROM bench.wide')
            result['postgresql_plan'] = [row[0] for row in cur.fetchall()]
        result['medians_seconds'] = {e: statistics.median(t['seconds'] for t in result['trials'] if t['engine'] == e and not t['warmup']) for e in ENGINES}
        result['status'] = 'complete'
        result['finished_utc'] = dt.datetime.now(dt.timezone.utc).isoformat()
        save()
    except BaseException as error:
        result.update(status='failed', error_type=type(error).__name__)
        save()
        raise


if __name__ == '__main__':
    main()
