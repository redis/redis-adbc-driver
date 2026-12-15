"""A/B frozen driver test binaries on one exclusively owned Software fixture.

The private root uses the config/CA/container receipt produced by copy-hset's
prepare.sh. Never run against shared data: this controller clears the database.
"""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import random
import ssl
import subprocess
import time
import urllib.parse
import urllib.request

import redis


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--root', type=Path, required=True)
    parser.add_argument('--confirm-exclusive-fixture', action='store_true', required=True)
    args = parser.parse_args()
    root = args.root
    cfg = json.loads((root / 'config.json').read_text())
    client = redis.Redis(host='localhost', port=6379, username='default', password=cfg['password'],
                         ssl=True, ssl_ca_certs=cfg['ca'], ssl_check_hostname=True, protocol=3)
    uid = cfg.get('database_uid', 1)
    auth = base64.b64encode(('admin@example.com:' + cfg['admin']).encode()).decode()

    def api(data=None):
        fields = 'status,query_performance_factor,data_persistence,aof_policy,replication,shards_count,bigstore,tls_mode,eviction_policy,memory_size,version,search,sched_policy,conns'
        url = 'https://localhost:19443/v1/bdbs/' + str(uid)
        if data is None:
            url += '?fields=' + fields
        request = urllib.request.Request(url,
                  data=None if data is None else json.dumps(data).encode(),
                  method='GET' if data is None else 'PUT',
                  headers={'Authorization': 'Basic ' + auth, 'Content-Type': 'application/json'})
        with urllib.request.urlopen(request, context=ssl.create_default_context(cafile=cfg['ca']), timeout=30) as response:
            return json.load(response)

    def gate(policy):
        value = api()
        assert value['status'] == 'active'
        assert value['query_performance_factor'] == {'active': True, 'scaling_factor': 4}
        assert value['search']['search-workers'] == 6
        assert value['sched_policy'] == 'mnp' and value['conns'] == 32
        assert value['eviction_policy'] == 'noeviction' and value['tls_mode'] == 'enabled'
        assert value['shards_count'] == 1 and not value['replication'] and not value.get('bigstore')
        assert value['data_persistence'] == policy
        if policy == 'aof':
            assert value['aof_policy'] == 'appendfsync-always'
        return {k: value[k] for k in ('version', 'query_performance_factor', 'data_persistence',
                'aof_policy', 'shards_count', 'replication', 'eviction_policy', 'sched_policy', 'conns')}

    def physical(policy):
        container = (root / 'container-id-private').read_text().strip()
        output = subprocess.check_output(['docker', 'exec', container, '/opt/redislabs/bin/shard-cli',
                  '--master', 'bdb:' + str(uid), '--', 'CONFIG', 'GET', 'appendonly', 'appendfsync'], text=True)
        tokens = output.split()
        assert 'appendonly' in tokens
        assert tokens[tokens.index('appendonly') + 1] == ('yes' if policy == 'aof' else 'no')
        if policy == 'aof':
            assert tokens[tokens.index('appendfsync') + 1] == 'always'
        return True

    def switch(policy):
        api({'data_persistence': policy, 'aof_policy': 'appendfsync-always'})
        deadline = time.monotonic() + 180
        while time.monotonic() < deadline:
            try:
                value = gate(policy)
                physical(policy)
                client.ping()
                return value
            except (AssertionError, redis.RedisError):
                time.sleep(1)
        raise TimeoutError('Durability policy did not become effective')

    original = api()
    assert original['data_persistence'] == 'aof' and original['aof_policy'] == 'appendfsync-always'
    result = {'scope': 'Actual native ADBC Arrow append, all public fields indexed before load',
              'server': 'Redis Software RAM, one primary/no replica, verified active 4x QPF',
              'source_sha256': hashlib.sha256(Path(__file__).read_bytes()).hexdigest(),
              'binaries_sha256': {arm: hashlib.sha256((root / (arm + '-tests')).read_bytes()).hexdigest()
                                  for arm in ('baseline', 'candidate')},
              'trials': [], 'complete': False}
    output = root / 'source-transactions.json'

    def save():
        output.write_text(json.dumps(result, indent=2) + '\n')

    env = dict(os.environ, REDIS_URI='rediss://default:' + urllib.parse.quote(cfg['password'], safe='') + '@localhost:6379/0',
               SSL_CERT_FILE=cfg['ca'], REDIS_RETAINED_TLS_CA_FILE=cfg['ca'],
               REDIS_RETAINED_CONTROL_PERSISTENCE='guaranteed')
    try:
        for policy in ('aof', 'disabled'):
            result[policy + '_preflight'] = switch(policy)
            cells = [(columns, tagged, arm) for columns in (3, 105)
                     for tagged in ((True, False) if policy == 'aof' else (True,))
                     for arm in ('baseline', 'candidate')]
            for repeat in range(-1, 7):
                order = list(cells)
                random.Random(1442 + repeat).shuffle(order)
                for columns, tagged, arm in order:
                    gate(policy)
                    # This task owns the entire disposable database and all of its indexes.
                    client.flushdb()
                    for index in client.execute_command('FT._LIST'):
                        client.execute_command('FT.DROPINDEX', index)
                    trial_file = root / 'last-profile.json'
                    trial_file.unlink(missing_ok=True)
                    run_env = dict(env, REDIS_SOURCE_INSERT_PROFILE=str(trial_file),
                               REDIS_SOURCE_INSERT_COLUMNS=str(columns), REDIS_SOURCE_INSERT_TAGGED=str(tagged).lower())
                    with (root / 'profile-private.log').open('ab') as log:
                        subprocess.run([str(root / (arm + '-tests')), '-test.run=^TestSourceInsertTransactionProfile$',
                                        '-test.count=1', '-test.timeout=180s'], env=run_env, stdout=log, stderr=log,
                                       check=True, timeout=200)
                    trial = json.loads(trial_file.read_text())
                    assert trial['validated'] and trial['rows'] == 10000 and trial['columns'] == columns and trial['tagged'] == tagged
                    trial.update(arm=arm, persistence=policy, repeat=repeat, warmup=repeat == -1, arrow_profile='fastest')
                    result['trials'].append(trial)
                    save()
                    print(json.dumps({k: trial[k] for k in ('arm', 'columns', 'tagged', 'persistence', 'repeat', 'seconds')}), flush=True)
            result[policy + '_postflight'] = gate(policy)
            assert physical(policy)
        assert len(result['trials']) == 96
        result['complete'] = True
    finally:
        try:
            result['original_policy_restored'] = switch('aof')['data_persistence'] == 'aof'
        finally:
            save()
    print('Completed and validated 96 driver A/B trials; original AOF policy restored.', flush=True)


if __name__ == '__main__':
    main()
