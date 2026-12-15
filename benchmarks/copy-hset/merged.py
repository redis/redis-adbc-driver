"""Matched typed COPY/ADBC/HSET inserts on fresh task-exclusive EC2 fixtures.

Destructive: clears all Redis data/indexes or replaces the PostgreSQL fixture.
Private configuration, credentials and operational logs must stay outside Git.
"""
import argparse
import datetime as dt
import hashlib
import importlib.metadata
import json
import os
from pathlib import Path
import random
import subprocess
import time
import urllib.parse

import benchmark as base


GROUPS = (128, 1000, 10000)
LIVE = 'copy_hset_live'


def arrow_input(rows):
    import pyarrow as pa
    types = [pa.int64()] + [pa.int32()] * 24 + [pa.int64()] * 24
    types += [pa.string()] * 32 + [pa.date32()] * 12 + [pa.timestamp('us')] * 12
    arrays = [pa.array([base.PREFIX + str(row[0]) for row in rows])]
    arrays += [pa.array([row[i] for row in rows], type=kind) for i, kind in enumerate(types)]
    return pa.Table.from_arrays(arrays, names=['__key', *base.NAMES])


def command_stats(config):
    cid = (Path(config['root']) / 'container-id-private').read_text().strip()
    raw = subprocess.check_output(['docker', 'exec', cid, '/opt/redislabs/bin/shard-cli',
          '--master', 'bdb:' + str(config['database_uid']), '--', 'INFO', 'commandstats'], text=True)
    out = {}
    for line in raw.splitlines():
        if line.startswith('cmdstat_'):
            name, rest = line.split(':', 1)
            fields = dict(part.split('=', 1) for part in rest.strip().split(','))
            out[name.removeprefix('cmdstat_')] = int(fields['calls'])
    assert out
    return out


class Redis(base.RedisTarget):
    def __init__(self, config):
        super().__init__(config)
        import redis
        self.reader = redis.Redis(host='localhost', port=6379, username='default',
            password=config['password'], ssl=True, ssl_ca_certs=config['ca'],
            ssl_check_hostname=True, protocol=3, socket_timeout=120,
            retry=redis.retry.Retry(redis.backoff.NoBackoff(), 0))
        assert self.reader.ping()
        self.index = base.INDEX

    def gate(self):
        value = super().gate()
        cid = (Path(self.config['root']) / 'container-id-private').read_text().strip()
        raw = subprocess.check_output(['docker', 'exec', cid, '/opt/redislabs/bin/shard-cli',
              '--master', 'bdb:' + str(self.config['database_uid']), '--', 'CONFIG', 'GET',
              'appendonly', 'appendfsync'], text=True).split()
        assert raw[raw.index('appendonly') + 1] == 'yes'
        assert raw[raw.index('appendfsync') + 1] == 'always'
        # Exclude nonessential internal Search settings from public evidence.
        value['search'] = {'search-workers': value['search']['search-workers']}
        limits = self.reader.execute_command('ARROW.HINSERT.LIMITS', base.PREFIX + 'limit-probe')
        assert limits == [1, 4096, 1048576, 65536], limits
        value['insert_limits'] = limits
        value['native_aof'] = {'appendonly': 'yes', 'appendfsync': 'always'}
        return value

    def setup(self, path):
        for index in self.r.execute_command('FT._LIST'):
            self.r.execute_command('FT.DROPINDEX', index)
        self.r.flushdb()
        if path.startswith('adbc_'):
            self.r.hset(base.PREFIX + 'seed', mapping=base.mapping(base.dataset(1)[0]))
            args = [self.config['cli'], 'live', 'register', '-prefix', base.PREFIX,
                    '-table', LIVE, '-apply']
            for name, kind in zip(base.NAMES, base.TYPES, strict=True):
                args += ['-type', name + '=' + kind, '-encoding', name + '=native']
            result = subprocess.run(args, env=driver_env(self.config), capture_output=True,
                                    text=True, timeout=300)
            (Path(self.config['root']) / 'registration-private.log').write_text(result.stdout + result.stderr)
            assert result.returncode == 0, 'registration failed; inspect private log'
            self.index = json.loads(result.stdout)['index']
            self.r.delete(base.PREFIX + 'seed')
            self.ready(True, 0)
        else:
            self.index = base.INDEX
            args = ['FT.CREATE', self.index, 'ON', 'HASH', 'PREFIX', 1, base.PREFIX, 'SCHEMA']
            for name, kind in zip(base.NAMES, base.TYPES, strict=True):
                args += [name, 'TAG' if kind == 'TEXT' else 'NUMERIC']
            self.r.execute_command(*args)
        info = self.r.execute_command('FT.INFO', self.index)
        if not isinstance(info, dict):
            info = dict(zip(info[::2], info[1::2]))
        attrs = info[b'attributes']
        actual = {}
        for attr in attrs:
            if not isinstance(attr, dict):
                # Attribute flags can leave an odd-length suffix; named pairs
                # before flags carry the identifier/attribute/type information.
                attr = {attr[i]: attr[i+1] for i in range(len(attr)-1)
                        if attr[i] in (b'identifier', b'attribute', b'type')}
            actual[attr[b'attribute'].decode()] = attr[b'type'].decode()
        assert all(actual[n] == ('TAG' if k == 'TEXT' else 'NUMERIC')
                   for n, k in zip(base.NAMES, base.TYPES, strict=True))
        self.index_proof = {'public_fields': len(base.NAMES), 'types': actual,
                            'created_before_timing': True}

    def ready(self, indexed, count):
        deadline = time.monotonic() + 120
        while time.monotonic() < deadline:
            info = self.reader.execute_command('FT.INFO', self.index)
            if not isinstance(info, dict):
                info = dict(zip(info[::2], info[1::2]))
            assert int(info.get(b'hash_indexing_failures', 0)) == 0
            if int(info[b'num_docs']) == count and int(info[b'indexing']) == 0:
                found = self.reader.execute_command('FT.SEARCH', self.index, '*', 'LIMIT', 0, 0)
                assert int(found[b'total_results'] if isinstance(found, dict) else found[0]) == count
                return
            time.sleep(.005)
        raise TimeoutError('Search visibility deadline')

    def validate(self, rows):
        # Driver registrations add metadata keys outside the application prefix.
        keys = list(self.r.scan_iter(match=base.PREFIX + '*', count=1000))
        assert len(keys) == len(rows)
        for start in range(0, len(rows), 128):
            chunk = rows[start:start+128]
            with self.r.pipeline(transaction=False) as pipe:
                for row in chunk:
                    pipe.hmget(base.PREFIX + str(row[0]), base.NAMES)
                actual = pipe.execute()
            assert actual == [[str(base.native(v)).encode() for v in row] for row in chunk]


def driver_env(config):
    uri = 'rediss://default:' + urllib.parse.quote(config['password'], safe='') + '@localhost:6379/0'
    return dict(os.environ, REDIS_URI=uri, SSL_CERT_FILE=config['ca'],
                REDIS_RETAINED_TLS_CA_FILE=config['ca'],
                REDIS_RETAINED_CONTROL_PERSISTENCE='guaranteed')


class ArrowClient:
    def __init__(self, config, backend):
        import adbc_driver_manager as manager
        self.manager = manager
        self.db = manager.AdbcDatabase(driver=config['driver'], uri=driver_env(config)['REDIS_URI'],
                  **{'adbc.redis.backend': backend, 'adbc.redis.arrow_profile': 'fastest',
                     'adbc.redis.tls_ca_file': config['ca'],
                     'adbc.redis.live_tables': 'true', 'adbc.redis.flex': 'false'})
        self.conn = manager.AdbcConnection(self.db)
        self.observer = manager.AdbcConnection(self.db)
        self.statements = []

    def bind(self, batches):
        assert not self.statements
        for batch in batches:
            statement = self.manager.AdbcStatement(self.conn)
            statement.set_options(**{'adbc.ingest.target_table': LIVE,
                'adbc.ingest.target_db_schema': 'redis_live',
                'adbc.ingest.mode': 'adbc.ingest.mode.append'})
            schema, array = batch.__arrow_c_array__()
            statement.bind(array, schema)
            self.statements.append((statement, batch.num_rows))

    def ingest(self):
        for statement, rows in self.statements:
            assert statement.execute_update() == rows

    def query(self, sql):
        import pyarrow as pa
        with self.manager.AdbcStatement(self.observer) as statement:
            statement.set_sql_query(sql)
            stream, _ = statement.execute_query()
            return pa.RecordBatchReader._import_from_c(stream.address).read_all()

    def count(self):
        result = self.query('SELECT COUNT(*) FROM redis_live.' + LIVE)
        assert result.column(0)[0].as_py() == 10000

    def validate(self, expected):
        import pyarrow.compute as pc
        result = self.query('SELECT ' + ','.join('"'+n+'"' for n in base.NAMES) +
                            ' FROM redis_live.' + LIVE)
        assert result.schema.equals(expected.schema, check_metadata=False), (result.schema, expected.schema)
        assert result.take(pc.sort_indices(result, sort_keys=[('id', 'ascending')])).equals(expected)

    def unbind(self):
        for statement, _ in self.statements:
            statement.close()
        self.statements = []

    def close(self):
        self.unbind()
        self.observer.close()
        self.conn.close()
        self.db.close()


class PostgreSQL(base.PostgreSQLTarget):
    def __init__(self, config):
        super().__init__(config)
        import psycopg
        self.observer = psycopg.connect(host='localhost', port=5432, user='postgres',
            password=config['password'], dbname='postgres', autocommit=True,
            sslmode='verify-full', sslrootcert=config['ca'])

    def setup(self, indexed):
        super().setup(indexed)
        self.index_proof = {'public_fields': 105, 'primary_key': 'id',
                            'valid_ready_indexes': 105, 'created_before_timing': True}

    def ready(self, indexed, count):
        assert self.observer.execute('SELECT COUNT(*) FROM ' + base.TABLE).fetchone() == (count,)

    def ingest_typed(self, chunks, path):
        binary = path == 'copy_binary'
        query = 'COPY ' + base.TABLE + ' FROM STDIN' + (' (FORMAT BINARY)' if binary else '')
        for chunk in chunks:
            with self.c.transaction():
                with self.c.cursor() as cur, cur.copy(query) as stream:
                    if binary:
                        stream.set_types(['int8'] + ['int4'] * 24 + ['int8'] * 24 +
                                         ['text'] * 32 + ['date'] * 12 + ['timestamp'] * 12)
                    for row in chunk:
                        stream.write_row(row)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root', type=Path, required=True)
    parser.add_argument('--confirm-exclusive-fixture', action='store_true', required=True)
    parser.add_argument('--smoke', action='store_true')
    args = parser.parse_args()
    root = args.root
    config = json.loads((root / 'config.json').read_text())
    config.update(root=str(root), driver=str(root/'driver-merged/go/build/libadbc_driver_redis.so'),
                  cli=str(root/'driver-merged/go/build/redis-adbc'))
    os.environ.update({k: v for k, v in driver_env(config).items() if k in
                      ('SSL_CERT_FILE', 'REDIS_RETAINED_TLS_CA_FILE', 'REDIS_RETAINED_CONTROL_PERSISTENCE')})
    assert sorted(os.sched_getaffinity(0)) == [4, 5, 6, 7]
    relative = next(line.split('::', 1)[1] for line in Path('/proc/self/cgroup').read_text().splitlines()
                    if line.startswith('0::'))
    cgroup = Path('/sys/fs/cgroup') / relative.lstrip('/')
    assert (cgroup/'memory.max').read_text().strip() == '4294967296'
    assert (cgroup/'memory.swap.max').read_text().strip() == '0'
    base.PREFIX = 'copy-hset:{copy}:'
    rows = base.dataset(10000)
    table = arrow_input(rows)
    expected = table.drop(['__key'])
    redis = config['engine'] == 'redis'
    target = Redis(config) if redis else PostgreSQL(config)
    cid = (root/'container-id-private').read_text().strip()
    container = json.loads(subprocess.check_output(['docker', 'inspect', cid]))[0]
    limits = container['HostConfig']
    assert limits['CpusetCpus'] == '0-3'
    assert limits['Memory'] == limits['MemorySwap'] == 16 * 1024**3
    if redis:
        builder = json.loads(subprocess.check_output(['docker', 'inspect', 'copy-merged-builder']))[0]
        assert not builder['State']['Running']
    paths = ['adbc_arrow', 'adbc_native', 'hset', 'hset_multi'] if redis else ['copy_text', 'copy_binary']
    groups = (1000,) if args.smoke else GROUPS
    batches = {n: table.to_batches(max_chunksize=n) for n in groups}
    chunks = {n: [rows[i:i+n] for i in range(0, len(rows), n)] for n in groups}
    output = root / ('matched-smoke.json' if args.smoke else 'matched.json')
    assert not output.exists(), 'refusing to overwrite prior results'
    result = {'engine': config['engine'], 'complete': False, 'rows': 10000, 'columns': 105,
              'started_utc': dt.datetime.now(dt.timezone.utc).isoformat(),
              'source_pins': json.loads((root/'source-pins.json').read_text()),
              'source_sha256': {name: hashlib.sha256((Path(__file__).parent/name).read_bytes()).hexdigest()
                               for name in ('merged.py', 'benchmark.py')},
              'fixture_sha256': base.digest_rows(rows),
              'transport': 'Verified CA/hostname TLS over Linux loopback via Docker published port',
              'resources': {'server_cpu_set': '0-3', 'server_memory_gib': 16,
                            'client_cpu_set': '4-7', 'client_memory_gib': 4, 'swap': False,
                            'server_image': container['Config']['Image']},
              'driver_profile': 'fastest', 'driver_flex': False,
              'arrow_insert_batch_rows': 'auto',
              'packages': {name: importlib.metadata.version(name) for name in
                           ('psycopg', 'redis', 'hiredis', 'pyarrow', 'adbc-driver-manager')},
              'scope': 'Typed inputs/binding and setup excluded; client encoding/submission through durable acknowledgment; independent count/visibility separately; exact validation excluded',
              'preflight': target.gate(), 'trials': []}
    if redis:
        result['driver_library_sha256'] = hashlib.sha256(Path(config['driver']).read_bytes()).hexdigest()
        result['module_proof'] = json.loads((root/'module-proof.json').read_text())
    base.save(output, result)
    for repeat in (range(1) if args.smoke else range(-1, 7)):
        cells = [(path, n) for path in paths for n in groups]
        random.Random(38197 + repeat).shuffle(cells)
        for path, n in cells:
            trial_preflight = target.gate()
            target.setup(path) if redis else target.setup(True)
            client = ArrowClient(config, path.removeprefix('adbc_')) if path.startswith('adbc_') else None
            if client:
                client.bind(batches[n])
            before = command_stats(config) if redis else {}
            start = time.perf_counter_ns()
            if client:
                client.ingest()
            elif redis:
                for chunk in chunks[n]:
                    with target.r.pipeline(transaction=path == 'hset_multi') as pipe:
                        for row in chunk:
                            pipe.hset(base.PREFIX + str(row[0]), mapping=base.mapping(row))
                        assert pipe.execute() == [105] * len(chunk)
            else:
                target.ingest_typed(chunks[n], path)
            ack = time.perf_counter_ns()
            target.ready(True, len(rows))
            if client:
                client.count()
            ready = time.perf_counter_ns()
            after = command_stats(config) if redis else {}
            target.validate(rows)
            if client:
                client.validate(expected)
                client.unbind()
                client.close()
            trial_postflight = target.gate()
            commands = {k: v-before.get(k, 0) for k, v in after.items()
                        if v > before.get(k, 0) and (k.startswith('arrow.') or k in ('hset', 'multi', 'exec', 'fcall'))}
            trial = {'path': path, 'batch_rows': n, 'repeat': repeat, 'warmup': repeat < 0,
                     'ack_seconds': (ack-start)/1e9, 'ready_seconds': (ready-start)/1e9,
                     'visibility_seconds': (ready-ack)/1e9, 'validated': True,
                     'exact_typed_sql_validated': bool(client) or not redis,
                     'commands': commands}
            trial['preflight'] = trial_preflight
            trial['postflight'] = trial_postflight
            trial['index_proof'] = target.index_proof
            result['trials'].append(trial)
            base.save(output, result)
            print(json.dumps({k: v for k, v in trial.items() if k != 'index_proof'}), flush=True)
    result.update(complete=True, postflight=target.gate(),
                  completed_utc=dt.datetime.now(dt.timezone.utc).isoformat())
    result['client_memory_events'] = dict(line.split() for line in (cgroup/'memory.events').read_text().splitlines())
    assert int(result['client_memory_events']['oom_kill']) == 0
    base.save(output, result)


if __name__ == '__main__':
    main()
