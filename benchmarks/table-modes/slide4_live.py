"""Repeat slide 4's three cases, including driver-index-owned live HASHes.

Run only against an exclusively owned, empty Redis Software RAM database.
Endpoints, credentials, registration receipts and typed data stay private.
The unchanged older harness modules supply ownership, type and value checks.
"""
import argparse
import concurrent.futures
import datetime as dt
import hashlib
import json
import multiprocessing
import os
import platform
from pathlib import Path
import statistics
import subprocess
import tempfile
import time

import adbc_driver_manager.dbapi as adbc
import pyarrow as pa
import requests

import run as base
import scenarios

MODES = ('managed', 'unmanaged', 'live', 'redis_py')
LIVE_TABLE = 'redis_live.bench_live'


def connect(cfg, mode):
    if mode != 'live':
        return base.connect(cfg)
    return adbc.connect(driver=cfg['driver'], autocommit=True, db_kwargs={
        'uri': cfg['uri'], 'adbc.redis.stream_batch_rows': '4096',
        'adbc.redis.live_tables': 'true'})


def table_name(mode):
    return LIVE_TABLE if mode == 'live' else 'bench.' + mode


def make_source(path):
    """Deterministic typed 100K x 105 fixture; not the old private source file."""
    ids = list(range(1, 100001))
    arrays = [pa.array(ids, type=pa.int64())]
    names = ['id']
    for number in range(24):
        arrays.append(pa.array([(i * (number + 1)) % 1000000 for i in ids], type=pa.int32()))
        names.append(f'i32_{number}')
    for number in range(24):
        arrays.append(pa.array([i * (number + 1) * 100003 for i in ids], type=pa.int64()))
        names.append(f'i64_{number}')
    for number in range(32):
        arrays.append(pa.array([f'value-{number:02d}-{i % 1000:04d}' for i in ids]))
        names.append(f'text_{number}')
    for number in range(12):
        arrays.append(pa.array([18262 + (i + number) % 366 for i in ids], type=pa.int32()).cast(pa.date32()))
        names.append(f'date_{number}')
    for number in range(12):
        arrays.append(pa.array([1577836800000000 + i * 1000003 + number for i in ids],
                               type=pa.int64()).cast(pa.timestamp('us')))
        names.append(f'timestamp_{number}')
    table = pa.Table.from_arrays(arrays, names=names)
    assert table.num_rows == 100000 and table.num_columns == 105
    with pa.OSFile(str(path), 'wb') as sink, pa.ipc.new_file(sink, table.schema) as out:
        out.write_table(table)


def live_read_worker(payload):
    cfg, mode, lo, hi, batch_rows, path = payload
    if mode != 'live':
        return base.read_worker(payload)
    schema = base.source(cfg['source']).schema
    first = None
    rows = 0
    with connect(cfg, mode) as c, c.cursor() as q:
        q.execute('SELECT ' + ','.join('"' + n + '"' for n in schema.names) + ' FROM ' + LIVE_TABLE)
        with pa.OSFile(path, 'wb') as sink, pa.ipc.new_stream(sink, schema) as out:
            for batch in q.fetch_record_batch():
                assert batch.schema.names == schema.names
                assert all(a.type == b.type for a, b in zip(batch.schema, schema))
                assert 0 < batch.num_rows <= batch_rows
                if first is None:
                    first = time.perf_counter()
                out.write_batch(pa.RecordBatch.from_arrays(batch.columns, schema=schema))
                rows += batch.num_rows
    assert first is not None
    import resource
    return {'rows': rows, 'first_batch_at': first,
            'peak_rss_bytes': resource.getrusage(resource.RUSAGE_SELF).ru_maxrss * 1024}


def live_write_worker(payload):
    cfg, mode, lo, count, batch_rows = payload
    if mode != 'live':
        return base.write_worker(payload)
    table = base.source(cfg['source']).slice(lo, count)
    written = 0
    with connect(cfg, mode) as c, c.cursor() as q:
        fields = ['__key'] + table.column_names + [base.ORDINAL]
        prefix = 'INSERT INTO ' + LIVE_TABLE + ' (' + ','.join('"' + n + '"' for n in fields) + ') VALUES '
        for batch in table.to_batches(max_chunksize=batch_rows):
            values = []
            for offset, row in enumerate(batch.to_pylist()):
                ordinal = lo + written + offset + 1
                cells = [base.PREFIX + str(ordinal), *row.values(), ordinal]
                values.append('(' + ','.join(base.literal(v) for v in cells) + ')')
            q.execute(prefix + ','.join(values))
            assert q.rowcount in (-1, batch.num_rows)
            written += batch.num_rows
    import resource
    return {'rows': written, 'peak_rss_bytes': resource.getrusage(resource.RUSAGE_SELF).ru_maxrss * 1024}


class Benchmark(base.Benchmark):
    def __init__(self, args):
        super().__init__(args)
        (self.work / 'owner-private.json').write_text(json.dumps({'owner': self.owner}))
        self.results.update(points=[], status='running', live_registration_proofs=[])
        affinity = sorted(os.sched_getaffinity(0))
        memory = int(Path('/sys/fs/cgroup/memory.max').read_text())
        assert affinity == [4, 5, 6, 7] and memory == 4294967296
        self.results['metadata'].update(
            started_utc=dt.datetime.now(dt.timezone.utc).isoformat(),
            client_architecture=platform.machine(), client_cpus=affinity,
            client_memory_limit_bytes=memory, gomaxprocs=os.environ['GOMAXPROCS'],
            modes=list(MODES), cases=['point_read', 'full_scan', 'sql_insert'],
            initial_server=self.gate(), point_rows=1000, point_columns=4,
            point_operations=32, point_repetitions=3, automatic_retries=0,
            source_generator='slide4_live.py make_source, deterministic-v1',
            old_private_source_reused=False,
            mode_order='normal on odd rounds, reversed on even rounds; warmup round -1',
            read_batch_rows=4096, clients=1,
            timing_scope={
                'point_read': 'Persistent client; each SQL execute/full typed Arrow fetch or HMGET plus typed conversion. Setup, validation and teardown excluded. Lazy first-operation transport is included.',
                'full_scan': 'Fresh spawned worker startup/imports, source schema read, connection, complete fetch/typed conversion, Arrow IPC output and worker shutdown. Fixture loading and independent validation excluded.',
                'sql_insert': 'Fresh spawned worker startup/imports, source conversion, connection, SQL INSERT or pipelined HSET, worker shutdown and external-source index visibility wait. Setup and independent validation excluded.'},
            harness_sha256={name: hashlib.sha256((Path(__file__).parent / name).read_bytes()).hexdigest()
                            for name in ['slide4_live.py', 'run.py', 'scenarios.py']})
        self.live_index = None
        self.save()

    def gate(self):
        result = super().gate()
        url = os.environ['REDIS_BENCH_API_URL'].rstrip('/') + '/bdbs'
        auth = (os.environ['REDIS_BENCH_API_USER'], os.environ['REDIS_BENCH_API_PASSWORD'])
        response = requests.get(url, auth=auth, verify=False, timeout=30)
        response.raise_for_status()
        db = next(b for b in response.json() if b['name'] == os.environ.get('REDIS_BENCH_DATABASE', 'adbc-test'))
        assert not db.get('bigstore'), 'Require Software RAM'
        assert db['status'] == 'active'
        result.update(distribution='Redis Software', mode='RAM', redis_version=db['version'],
                      primary_shards=db['shards_count'], noeviction=db['eviction_policy'] == 'noeviction')
        assert result['memory_bytes'] == 4294967296
        return result

    def register_live(self, schema, rows):
        args = [self.cfg['cli'], 'live', 'register', '-prefix', base.PREFIX,
                '-table', 'bench_live', '-apply']
        for field in [*schema, pa.field(base.ORDINAL, pa.int64())]:
            args += ['-type', field.name + '=' + base.sql_type(field), '-encoding', field.name + '=native']
        r = subprocess.run(args, env={**os.environ, 'REDIS_URI': self.cfg['uri']},
                           capture_output=True, text=True, timeout=300)
        (self.work / 'live-registration-private.log').write_text(r.stdout + r.stderr)
        if r.returncode:
            raise RuntimeError('Live registration failed; inspect private receipt')
        self.live_index = json.loads(r.stdout)['index']
        self.ready_live(rows)

    def ready_live(self, rows):
        deadline = time.monotonic() + 180
        with base.client(self.cfg) as r:
            while time.monotonic() < deadline:
                raw = r.execute_command('FT.INFO', self.live_index)
                info = raw if isinstance(raw, dict) else dict(zip(raw[::2], raw[1::2]))
                if int(info[b'num_docs']) == rows and int(info[b'indexing']) == 0:
                    assert int(info.get(b'hash_indexing_failures', 0)) == 0
                    return
                time.sleep(.02)
        raise TimeoutError('Live index readiness')

    def validate_sql(self, mode, expected):
        if mode != 'live':
            return super().validate_sql(mode, expected)
        with connect(self.cfg, mode) as c, c.cursor() as q:
            q.execute('SELECT ' + ','.join('"' + n + '"' for n in expected.column_names) + ' FROM ' + LIVE_TABLE)
            actual = q.fetch_arrow_table()
        assert base.canonical(actual, expected.schema).equals(
            base.canonical(expected, expected.schema), check_metadata=False)

    def setup_reads(self, table, source_path):
        self.reset()
        base.setup_managed(self.cfg, table)
        base.raw_create(self.cfg, table.schema)
        cfg = {**self.cfg, 'source': str(source_path)}
        base.write_worker((cfg, 'redis_py', 0, table.num_rows, 1000))
        base.ready(cfg, table.num_rows)
        base.register(cfg, table.schema, self.work / 'unmanaged-registration-private.log')
        # The read-only fixture shares application HASHes between unmanaged,
        # live and raw clients. Each SQL mode still uses its own index manager.
        self.register_live(table.schema, table.num_rows)
        self.ready_live(table.num_rows)
        for mode in ('managed', 'unmanaged', 'live'):
            self.validate_sql(mode, table)
        self.validate_raw(table)
        self.results['live_registration_proofs'].append({
            'case': 'point_read' if table.num_columns == 4 else 'full_scan',
            'data_owner': 'application', 'index_owner': 'driver',
            'live_tables_option': True, 'rows': table.num_rows,
            'columns': table.num_columns, 'sql_values_and_types_verified': True})
        self.save()

    def point_reads(self):
        table = scenarios.dataset(1000)
        path = self.work / 'point-source-private.arrow'
        with pa.OSFile(str(path), 'wb') as sink, pa.ipc.new_file(sink, table.schema) as out:
            out.write_table(table)
        self.setup_reads(table, path)
        with base.connect(self.cfg) as c, c.cursor() as q:
            q.execute('SELECT id,__rowid FROM bench.managed')
            mapping = {v['id']: v['__rowid'] for v in q.fetch_arrow_table().to_pylist()}
        assert len(mapping) == 1000
        for repeat in range(-1, 3):
            for mode in (MODES if repeat % 2 else reversed(MODES)):
                self.gate()
                values = []
                times = []
                if mode == 'redis_py':
                    with base.client(self.cfg) as r:
                        for index in range(32):
                            start = time.perf_counter_ns()
                            value = scenarios.operation_call(self.cfg, mode, 'point_read', index, 1000, mapping, None, r)
                            times.append(time.perf_counter_ns() - start)
                            values.append(value)
                else:
                    with connect(self.cfg, mode) as c, c.cursor() as q:
                        for index in range(32):
                            key = scenarios.point_id('point_read', index, 1000)
                            start = time.perf_counter_ns()
                            if mode == 'live':
                                q.execute('SELECT id,grp,amount,label FROM ' + LIVE_TABLE + ' WHERE __key=' + base.literal(base.PREFIX + str(key)))
                                value = q.fetch_arrow_table()
                            else:
                                value = scenarios.operation_call(self.cfg, mode, 'point_read', index, 1000, mapping, q, None)
                            times.append(time.perf_counter_ns() - start)
                            values.append(value)
                for index, value in enumerate(values):
                    expected = pa.Table.from_pylist([scenarios.record(scenarios.point_id('point_read', index, 1000))], schema=scenarios.SCHEMA)
                    assert base.canonical(value, expected.schema).equals(expected, check_metadata=False)
                self.results['points'].append({'case': 'point_read', 'mode': mode,
                    'repeat': repeat, 'warmup': repeat < 0, 'operations': 32,
                    'rows_per_result': 1, 'columns': 4, 'latency_ns': times,
                    'validated': True, 'exact_arrow_types': True})
                self.save()
                print('point_read', mode, repeat, 'validated', flush=True)

    def full_scans(self):
        self.setup_reads(self.expected, self.args.source)
        for repeat in range(-1, 6):
            for mode in (MODES if repeat % 2 else reversed(MODES)):
                self.gate()
                with tempfile.TemporaryDirectory(dir=self.work) as directory:
                    path = str(Path(directory) / 'result.arrow')
                    payload = (self.cfg, mode, 1, 100000, 4096, path)
                    start = time.perf_counter()
                    with concurrent.futures.ProcessPoolExecutor(1, mp_context=multiprocessing.get_context('spawn')) as pool:
                        worker = pool.submit(live_read_worker, payload).result()
                    elapsed = time.perf_counter() - start
                    actual = pa.ipc.open_stream(path).read_all()
                    assert base.canonical(actual, self.expected.schema).equals(self.sorted, check_metadata=False)
                assert worker['rows'] == 100000
                self.results['reads'].append({'case': 'full_scan', 'mode': mode,
                    'repeat': repeat, 'warmup': repeat < 0, 'seconds': elapsed,
                    'rows': 100000, 'columns': 105, 'readers': 1, 'batch_rows': 4096,
                    'first_batch_seconds': worker['first_batch_at'] - start,
                    'peak_worker_rss_bytes': worker['peak_rss_bytes'],
                    'validated': True, 'exact_arrow_types': True})
                self.save()
                print('full_scan', mode, repeat, 'validated', flush=True)

    def inserts(self):
        expected = self.expected.slice(0, 10000)
        for repeat in range(-1, 3):
            for mode in (MODES if repeat % 2 else reversed(MODES)):
                self.reset()
                base.setup_managed(self.cfg, expected.slice(0, 0))
                if mode in ('unmanaged', 'redis_py'):
                    base.raw_create(self.cfg, expected.schema)
                if mode == 'unmanaged':
                    base.seed(self.cfg, expected.slice(0, 1))
                    base.register(self.cfg, expected.schema, self.work / 'unmanaged-registration-private.log')
                if mode == 'live':
                    base.write_worker((self.cfg, 'redis_py', 0, 1, 1000))
                    self.register_live(expected.schema, 1)
                if mode in ('unmanaged', 'live'):
                    with base.client(self.cfg) as r:
                        r.delete(base.PREFIX + '1')
                    self.ready_live(0) if mode == 'live' else base.ready(self.cfg, 0)
                self.gate()
                start = time.perf_counter()
                with concurrent.futures.ProcessPoolExecutor(1, mp_context=multiprocessing.get_context('spawn')) as pool:
                    worker = pool.submit(live_write_worker, (self.cfg, mode, 0, 10000, 1000)).result()
                if mode != 'managed':
                    self.ready_live(10000) if mode == 'live' else base.ready(self.cfg, 10000)
                elapsed = time.perf_counter() - start
                assert worker['rows'] == 10000
                if mode != 'redis_py':
                    self.validate_sql(mode, expected)
                if mode != 'managed':
                    self.validate_raw(expected)
                self.results['writes'].append({'case': 'sql_insert', 'mode': mode,
                    'repeat': repeat, 'warmup': repeat < 0, 'seconds': elapsed,
                    'rows': 10000, 'columns': 105, 'writers': 1, 'batch_rows': 1000,
                    'api': 'hset' if mode == 'redis_py' else 'sql',
                    'peak_worker_rss_bytes': worker['peak_rss_bytes'],
                    'validated': True, 'exact_arrow_types': True})
                self.save()
                print('sql_insert', mode, repeat, 'validated', flush=True)

    def run(self):
        self.point_reads()
        self.full_scans()
        self.inserts()
        self.results['completed_utc'] = dt.datetime.now(dt.timezone.utc).isoformat()
        self.results['final_server'] = self.gate()
        events = dict(line.split() for line in Path('/sys/fs/cgroup/memory.events').read_text().splitlines())
        assert int(events['oom_kill']) == 0
        self.results['client_memory_events'] = {k: int(v) for k, v in events.items()}
        self.reset()
        with base.client(self.cfg) as r:
            assert r.get(base.MARKER) == self.owner.encode()
            r.flushdb()
            assert r.dbsize() == 0 and not r.execute_command('FT._LIST')
        self.results['owned_database_verified_empty'] = True
        self.results['status'] = 'complete'
        self.save()


def main():
    p = argparse.ArgumentParser(description=__doc__)
    for name in ('source', 'driver', 'cli', 'work'):
        p.add_argument('--' + name, type=Path, required=True)
    p.add_argument('--version', required=True)
    p.add_argument('--dedicated-empty-server', action='store_true', required=True)
    args = p.parse_args()
    args.read_repeats = 6
    args.write_repeats = 3
    args.write_rows = 10000
    args.sql_batch_rows = 1000
    if args.source.exists():
        p.error('Use a new source path; the public deterministic generator creates it')
    args.source.parent.mkdir(parents=True, exist_ok=True)
    make_source(args.source)
    b = Benchmark(args)
    try:
        b.run()
    except Exception as error:
        b.results['status'] = 'failed'
        b.results['failures'].append({'error_type': type(error).__name__})
        b.save()
        raise


if __name__ == '__main__':
    main()
