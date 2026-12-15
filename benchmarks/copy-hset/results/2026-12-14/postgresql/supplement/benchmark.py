"""Native bulk ingestion comparison. Endpoints and receipts stay outside Git.

Use only fresh task-owned PostgreSQL and Redis Software fixtures. This program
refuses nonempty targets. No automatic write retries or uncertain-write replay.
"""
import argparse
import base64
import datetime as dt
import hashlib
import importlib.metadata
import json
from pathlib import Path
import platform
import random
import ssl
import time
import urllib.request

NAMES = (['id'] + [f'i32_{n}' for n in range(24)] +
         [f'i64_{n}' for n in range(24)] + [f'text_{n}' for n in range(32)] +
         [f'date_{n}' for n in range(12)] + [f'timestamp_{n}' for n in range(12)])
TYPES = ['BIGINT'] + ['INTEGER'] * 24 + ['BIGINT'] * 24 + ['TEXT'] * 32 + ['DATE'] * 12 + ['TIMESTAMP'] * 12
EPOCH = dt.datetime(1970, 1, 1)
DATE_EPOCH = EPOCH.date()
PREFIX = 'copy-hset:'
INDEX = 'copy_hset_index'
TABLE = 'copy_hset_data'


def dataset(count):
    return [(i, *[(i * (n + 1)) % 1000000 for n in range(24)],
             *[i * (n + 1) * 100003 for n in range(24)],
             *[f'value-{n:02d}-{i % 1000:04d}' for n in range(32)],
             *[DATE_EPOCH + dt.timedelta(days=18262 + (i + n) % 366) for n in range(12)],
             *[EPOCH + dt.timedelta(microseconds=1577836800000000 + i * 1000003 + n) for n in range(12)])
            for i in range(1, count + 1)]


def native(value):
    if isinstance(value, dt.datetime):
        delta = value - EPOCH
        return (delta.days * 86400 + delta.seconds) * 1000000 + delta.microseconds
    if isinstance(value, dt.date):
        return (value - DATE_EPOCH).days
    return value


def mapping(row):
    return {name: native(value) for name, value in zip(NAMES, row, strict=True)}


def resp_command(row):
    args = ['HSET', PREFIX + str(row[0])]
    for name, value in mapping(row).items():
        args.extend((name, str(value)))
    encoded = [arg.encode() for arg in args]
    return b'*' + str(len(args)).encode() + b'\r\n' + b''.join(
        b'$' + str(len(arg)).encode() + b'\r\n' + arg + b'\r\n' for arg in encoded)


def copy_text(rows):
    # Fixture contains no NULLs, tabs, newlines or backslashes. Fail if extended.
    lines = []
    for row in rows:
        fields = [v.isoformat(sep=' ') if isinstance(v, dt.datetime) else str(v) for v in row]
        assert all(not any(ch in v for ch in '\t\n\r\\') for v in fields)
        lines.append('\t'.join(fields) + '\n')
    return ''.join(lines).encode()


def digest_rows(rows):
    digest = hashlib.sha256()
    for row in rows:
        digest.update(json.dumps([native(v) for v in row], separators=(',', ':')).encode() + b'\n')
    return digest.hexdigest()


def save(path, value):
    tmp = path.with_suffix('.tmp')
    tmp.write_text(json.dumps(value, indent=2) + '\n')
    tmp.replace(path)


class RedisTarget:
    def __init__(self, config):
        import redis
        self.config = config
        self.r = redis.Redis(host='localhost', port=6379, username='default',
                             password=config['password'], ssl=True,
                             ssl_ca_certs=config['ca'], ssl_check_hostname=True,
                             protocol=3, socket_timeout=120, socket_connect_timeout=10,
                             retry=redis.retry.Retry(redis.backoff.NoBackoff(), 0))
        assert self.r.ping()
        assert self.r.dbsize() == 0, 'Requires an empty task-owned database'
        conn = self.r.connection_pool.get_connection()
        try:
            assert 'hiredis' in type(conn._parser).__module__
        finally:
            self.r.connection_pool.release(conn)

    def api(self):
        cfg = self.config
        auth = base64.b64encode(('admin@example.com:' + cfg['admin']).encode()).decode()
        fields = 'status,query_performance_factor,data_persistence,aof_policy,replication,shards_count,bigstore,tls_mode,eviction_policy,memory_size,version,search,sched_policy,conns'
        req = urllib.request.Request('https://localhost:19443/v1/bdbs/' + str(cfg.get('database_uid', 1)) + '?fields=' + fields,
                                     headers={'Authorization': 'Basic ' + auth})
        with urllib.request.urlopen(req, context=ssl.create_default_context(cafile=cfg['ca']), timeout=20) as response:
            return json.load(response)

    def gate(self):
        d = self.api()
        assert d['status'] == 'active'
        assert d['query_performance_factor'] == {'active': True, 'scaling_factor': 4}
        assert d['data_persistence'] == 'aof' and d['aof_policy'] == 'appendfsync-always'
        assert d['replication'] is False and d['shards_count'] == 1 and not d.get('bigstore')
        assert d['tls_mode'] == 'enabled' and d['eviction_policy'] == 'noeviction'
        assert d['memory_size'] == 4 * 1024**3
        assert d['search']['search-workers'] == 6 and d['sched_policy'] == 'mnp' and d['conns'] == 32
        return {k: d.get(k) for k in ('version', 'data_persistence', 'aof_policy', 'replication',
                'shards_count', 'query_performance_factor', 'search', 'sched_policy', 'conns', 'memory_size')}

    def setup(self, indexed):
        # Only this fresh task-owned database is ever flushed.
        self.r.flushdb()
        if indexed:
            args = ['FT.CREATE', INDEX, 'ON', 'HASH', 'PREFIX', 1, PREFIX, 'SCHEMA']
            for name, kind in zip(NAMES, TYPES, strict=True):
                args += [name, 'TAG' if kind == 'TEXT' else 'NUMERIC']
            self.r.execute_command(*args)
        assert self.r.dbsize() == 0

    def ingest(self, rows, batch_rows, encoding, prepared):
        for start in range(0, len(rows), batch_rows):
            chunk = rows[start:start + batch_rows]
            if encoding == 'typed':
                with self.r.pipeline(transaction=False) as pipe:
                    for row in chunk:
                        pipe.hset(PREFIX + str(row[0]), mapping=mapping(row))
                    assert pipe.execute() == [105] * len(chunk)
            else:
                conn = self.r.connection_pool.get_connection()
                try:
                    conn.send_packed_command([prepared[start // batch_rows]], check_health=False)
                    for _ in chunk:
                        assert conn.read_response() == 105
                except BaseException:
                    conn.disconnect()
                    raise
                finally:
                    self.r.connection_pool.release(conn)

    def ready(self, indexed, count):
        if not indexed:
            return
        deadline = time.monotonic() + 120
        while time.monotonic() < deadline:
            info = self.r.execute_command('FT.INFO', INDEX)
            if not isinstance(info, dict):
                info = dict(zip(info[::2], info[1::2]))
            assert int(info.get(b'hash_indexing_failures', 0)) == 0
            if int(info[b'num_docs']) == count and int(info[b'indexing']) == 0:
                result = self.r.execute_command('FT.SEARCH', INDEX, '*', 'LIMIT', 0, 0)
                total = result[b'total_results'] if isinstance(result, dict) else result[0]
                assert int(total) == count
                return
            time.sleep(.005)
        raise TimeoutError('Search visibility deadline')

    def validate(self, rows):
        assert self.r.dbsize() == len(rows)
        for start in range(0, len(rows), 128):
            chunk = rows[start:start + 128]
            with self.r.pipeline(transaction=False) as pipe:
                for row in chunk:
                    pipe.hmget(PREFIX + str(row[0]), NAMES)
                actual = pipe.execute()
            expected = [[str(native(v)).encode() for v in row] for row in chunk]
            assert actual == expected, 'Exact HASH values differ'


class PostgreSQLTarget:
    def __init__(self, config):
        import psycopg
        self.c = psycopg.connect(host='localhost', port=5432, user='postgres',
                                 password=config['password'], dbname='postgres',
                                 sslmode='verify-full', sslrootcert=config['ca'], autocommit=True)
        assert self.c.execute('SELECT to_regclass(%s)', (TABLE,)).fetchone()[0] is None

    def gate(self):
        settings = dict(self.c.execute("SELECT name, setting FROM pg_settings WHERE name = ANY(%s)",
                        (['fsync', 'synchronous_commit', 'full_page_writes', 'wal_level', 'shared_buffers',
                          'max_wal_size', 'checkpoint_timeout', 'ssl', 'server_version'],)).fetchall())
        assert all(settings[k] == 'on' for k in ('fsync', 'synchronous_commit', 'full_page_writes', 'ssl'))
        assert self.c.execute('SELECT ssl FROM pg_stat_ssl WHERE pid=pg_backend_pid()').fetchone()[0]
        return settings

    def setup(self, indexed):
        self.c.execute(f'DROP TABLE IF EXISTS {TABLE}')
        fields = ','.join(f'{name} {kind} NOT NULL' for name, kind in zip(NAMES, TYPES, strict=True))
        self.c.execute(f'CREATE TABLE {TABLE} ({fields}, PRIMARY KEY (id))')
        if indexed:
            for name in NAMES[1:]:
                self.c.execute(f'CREATE INDEX ON {TABLE} ({name})')
        # All indexes must exist and be valid before the first timed row.
        indexes = self.c.execute('SELECT count(*), bool_and(indisvalid AND indisready) FROM pg_index WHERE indrelid=%s::regclass', (TABLE,)).fetchone()
        assert indexes == (105 if indexed else 1, True)
        assert self.c.execute('SELECT relpersistence FROM pg_class WHERE oid=%s::regclass', (TABLE,)).fetchone()[0] == 'p'

    def ingest(self, rows, batch_rows, encoding, prepared):
        for start in range(0, len(rows), batch_rows):
            with self.c.transaction():
                with self.c.cursor() as cur, cur.copy(f'COPY {TABLE} FROM STDIN') as stream:
                    if encoding == 'typed':
                        for row in rows[start:start + batch_rows]:
                            stream.write_row(row)
                    else:
                        stream.write(prepared[start // batch_rows])

    def ready(self, indexed, count):
        # PostgreSQL commit already includes index visibility; no extra command.
        pass

    def validate(self, rows):
        with self.c.cursor() as cur:
            cur.execute(f'SELECT * FROM {TABLE} ORDER BY id')
            assert cur.fetchall() == rows, 'Exact typed PostgreSQL values differ'


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--engine', choices=['redis', 'postgresql'], required=True)
    parser.add_argument('--config', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--rows', type=int, default=10000)
    parser.add_argument('--repeats', type=int, default=7)
    args = parser.parse_args()
    assert args.rows > 0 and args.repeats >= 3
    config = json.loads(args.config.read_text())
    rows = dataset(args.rows)
    target = RedisTarget(config) if args.engine == 'redis' else PostgreSQLTarget(config)
    preparations = {}
    for batch_rows in (1000, args.rows):
        for encoding in ('typed', 'preencoded'):
            preparations[(batch_rows, encoding)] = None if encoding == 'typed' else [
                b''.join(resp_command(row) for row in rows[start:start + batch_rows]) if args.engine == 'redis'
                else copy_text(rows[start:start + batch_rows]) for start in range(0, len(rows), batch_rows)]
    packages = {p: importlib.metadata.version(p) for p in ('psycopg', 'redis', 'hiredis')}
    result = {'engine': args.engine, 'rows': len(rows), 'columns': len(NAMES), 'source_sha256': hashlib.sha256(Path(__file__).read_bytes()).hexdigest(),
              'fixture_sha256': digest_rows(rows), 'packages': packages, 'platform': {'os': platform.system(), 'machine': platform.machine(), 'python': platform.python_version()},
              'transport': 'verified TLS over Linux localhost TCP via Docker published loopback port',
              'durability': 'local disk durable acknowledgment; no replica', 'preflight': target.gate(), 'trials': []}
    save(args.output, result)
    for repeat in range(-1, args.repeats):
        cells = [(indexed, encoding, batch_rows) for indexed in (False, True) for encoding in ('typed', 'preencoded') for batch_rows in (1000, args.rows)]
        random.Random(13019 + repeat).shuffle(cells)
        for indexed, encoding, batch_rows in cells:
            target.gate()
            target.setup(indexed)
            prepared = preparations[(batch_rows, encoding)]
            start = time.perf_counter_ns()
            target.ingest(rows, batch_rows, encoding, prepared)
            acknowledged = time.perf_counter_ns()
            target.ready(indexed, len(rows))
            visible = time.perf_counter_ns()
            target.validate(rows)
            target.gate()
            result['trials'].append({'repeat': repeat, 'warmup': repeat < 0, 'indexed': indexed,
                    'encoding': encoding, 'batch_rows': batch_rows,
                    'ack_seconds': (acknowledged - start) / 1e9, 'ready_seconds': (visible - start) / 1e9,
                    'visibility_wait_seconds': (visible - acknowledged) / 1e9,
                    'validated': True})
            save(args.output, result)
            print(json.dumps({'engine': args.engine, **result['trials'][-1]}), flush=True)
    result['postflight'] = target.gate()
    result['complete'] = True
    save(args.output, result)


if __name__ == '__main__':
    main()
