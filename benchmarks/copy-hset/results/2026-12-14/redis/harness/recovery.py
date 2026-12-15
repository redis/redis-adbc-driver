"""Verify acknowledged fixture data after SIGKILL/restart of the owned container.

This is a process/container recovery check, not a VM/storage/zone-loss test.
Redis Software management metadata is checkpointed before killing its container;
row durability still uses the verified AOF-every-write policy.
"""
import argparse
import base64
import json
from pathlib import Path
import ssl
import subprocess
import time
import urllib.request

import benchmark as b


def docker(*arguments):
    return subprocess.check_output(['docker', *arguments], text=True).strip()


def addresses(container):
    data = json.loads(docker('inspect', container))[0]
    return {name: values['IPAddress'] for name, values in data['NetworkSettings']['Networks'].items()}


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--root', type=Path, required=True)
    parser.add_argument('--resume', action='store_true', help='Observe the previous killed container without killing again')
    args = parser.parse_args()
    root = args.root
    cfg = json.loads((root / 'config.json').read_text())
    engine = cfg['engine']
    assert json.loads((root / 'supplement.json').read_text())['complete']
    rows = b.dataset(10000)
    container = (root / 'container-id-private').read_text().strip()
    before_addresses = addresses(container)
    result = {'engine': engine, 'rows': len(rows), 'columns': len(b.NAMES),
              'fixture_sha256': b.digest_rows(rows), 'kill_signal': 'SIGKILL',
              'scope': 'Acknowledged data survives process/container restart; no VM/storage/zone-loss test'}
    if not args.resume:
        if engine == 'redis':
            import redis
            target = b.RedisTarget.__new__(b.RedisTarget)
            target.config = cfg
            target.r = redis.Redis(host='localhost', port=6379, username='default', password=cfg['password'],
                                   ssl=True, ssl_ca_certs=cfg['ca'], ssl_check_hostname=True, protocol=3,
                                   socket_timeout=20, socket_connect_timeout=5)
            result['preflight'] = target.gate()
            target.validate(rows)
            names = target.r.execute_command('FT._LIST')
            if not names:
                command = ['FT.CREATE', b.INDEX, 'ON', 'HASH', 'PREFIX', 1, b.PREFIX, 'SCHEMA']
                for name, kind in zip(b.NAMES, b.TYPES, strict=True):
                    command += [name, 'TAG' if kind == 'TEXT' else 'NUMERIC']
                target.r.execute_command(*command)
            target.ready(True, len(rows))
            conn = target.r.connection_pool.get_connection()
            try:
                result['tls'] = {'protocol': conn._sock.version(), 'cipher': conn._sock.cipher()[0], 'bits': conn._sock.cipher()[2]}
            finally:
                target.r.connection_pool.release(conn)
            assert docker('exec', container, 'ccs-cli', '--quiet', '--local', 'SAVE') == 'OK'
            result['management_config_checkpointed'] = True
            target.r.close()
        else:
            import psycopg
            options = dict(host='localhost', port=5432, user='postgres', password=cfg['password'],
                           dbname='postgres', sslmode='verify-full', sslrootcert=cfg['ca'],
                           connect_timeout=5, autocommit=True)
            target = b.PostgreSQLTarget.__new__(b.PostgreSQLTarget)
            target.c = psycopg.connect(**options)
            result['preflight'] = target.gate()
            target.validate(rows)
            tls = target.c.execute('SELECT version,cipher,bits FROM pg_stat_ssl WHERE pid=pg_backend_pid()').fetchone()
            result['tls'] = dict(zip(('protocol', 'cipher', 'bits'), tls))
            target.c.close()
        docker('kill', '--signal=KILL', container)
        docker('start', container)
    else:
        assert engine == 'redis', 'Resume is limited to the long Redis AOF replay observer'
        import redis
        target = b.RedisTarget.__new__(b.RedisTarget)
        target.config = cfg
        result['resumed_observer_after_early_deadline'] = True
    deadline = time.monotonic() + 900
    while time.monotonic() < deadline:
        try:
            if engine == 'redis':
                target.r = redis.Redis(host='localhost', port=6379, username='default', password=cfg['password'],
                                       ssl=True, ssl_ca_certs=cfg['ca'], ssl_check_hostname=True, protocol=3,
                                       socket_timeout=20, socket_connect_timeout=5)
                target.r.ping()
            else:
                target.c = psycopg.connect(**options)
            result['postflight'] = target.gate()
            break
        except Exception:
            time.sleep(1)
    else:
        raise RuntimeError('Owned container recovery deadline; inspect private logs')
    assert addresses(container) == before_addresses, 'Container private addresses changed'
    result['stable_container_addresses'] = True
    if engine == 'redis':
        auth = base64.b64encode(('admin@example.com:' + cfg['admin']).encode()).decode()
        req = urllib.request.Request('https://localhost:19443/v1/bdbs/' + str(cfg['database_uid']) + '/shards',
                                     headers={'Authorization': 'Basic ' + auth})
        # The data endpoint can accept requests before the management view becomes active.
        while time.monotonic() < deadline:
            with urllib.request.urlopen(req, context=ssl.create_default_context(cafile=cfg['ca']), timeout=20) as f:
                shards = json.load(f)
            if len(shards) == 1 and shards[0]['role'] == 'master' and shards[0]['status'] == 'active':
                break
            time.sleep(1)
        else:
            raise RuntimeError('Recovered primary did not become active')
        target.ready(True, len(rows))
        conn = target.r.connection_pool.get_connection()
        try:
            result['tls'] = {'protocol': conn._sock.version(), 'cipher': conn._sock.cipher()[0], 'bits': conn._sock.cipher()[2]}
        finally:
            target.r.connection_pool.release(conn)
        result['active_primary_roles_verified'] = True
        result['search_index_ready'] = True
        raw = docker('exec', container, '/opt/redislabs/bin/shard-cli', '--master',
                     'bdb:' + str(cfg['database_uid']), '--', 'CONFIG', 'GET', 'appendonly', 'appendfsync')
        assert 'appendonly' in raw and 'yes' in raw and 'appendfsync' in raw and 'always' in raw
        result['physical_primary_aof_every_write_verified'] = True
    else:
        indexed = json.loads((root / 'supplement.json').read_text())['trials'][-1]['indexed']
        indexes = target.c.execute('SELECT count(*),bool_and(indisready AND indisvalid) FROM pg_index WHERE indrelid=%s::regclass', (b.TABLE,)).fetchone()
        assert indexes == (105 if indexed else 1, True)
        result['indexes_ready'] = True
    target.validate(rows)
    result['all_values_validated'] = True
    result['complete'] = True
    b.save(root / 'recovery.json', result)
    print(json.dumps({'engine': engine, 'complete': True, 'all_values_validated': True}), flush=True)


if __name__ == '__main__':
    main()
