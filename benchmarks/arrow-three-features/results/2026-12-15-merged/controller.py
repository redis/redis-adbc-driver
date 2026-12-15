"""Merged-head rerun on an externally verified, task-exclusive Software fixture.

This clears the fixture's entire database and all Search indexes between trials.
The private config/CA/container receipts come from copy-hset/prepare.sh.
"""
import argparse
import base64
import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import platform
import random
import re
import ssl
import subprocess
import urllib.parse
import urllib.request
import zipfile

import redis


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--root', type=Path, required=True)
    parser.add_argument('--confirm-exclusive-fixture', action='store_true', required=True)
    parser.add_argument('--phase', required=True)
    parser.add_argument('--host-label', choices=('A', 'B'), required=True)
    parser.add_argument('--module', choices=('base', 'new'), required=True)
    parser.add_argument('--arm', choices=('baseline', 'merged'), action='append')
    parser.add_argument('--smoke', action='store_true')
    args = parser.parse_args()
    assert re.fullmatch(r'[a-z0-9-]+', args.phase)
    root = args.root
    cfg = json.loads((root / 'config.json').read_text())
    pins = json.loads((root / 'source-pins.json').read_text())
    ca = cfg['ca']
    tls = ssl.create_default_context(cafile=ca)
    client = redis.Redis(host='localhost', port=6379, username='default',
                         password=cfg['password'], ssl=True, ssl_ca_certs=ca,
                         ssl_check_hostname=True, protocol=3)
    uid = cfg['database_uid']
    auth = base64.b64encode(('admin@example.com:' + cfg['admin']).encode()).decode()
    fields = ('status,query_performance_factor,data_persistence,aof_policy,replication,'
              'shards_count,bigstore,tls_mode,eviction_policy,memory_size,version,'
              'search,sched_policy,conns')
    container = (root / 'container-id-private').read_text().strip()

    def gate():
        request = urllib.request.Request(
            f'https://localhost:19443/v1/bdbs/{uid}?fields={fields}',
            headers={'Authorization': 'Basic ' + auth})
        with urllib.request.urlopen(request, context=tls, timeout=30) as response:
            value = json.load(response)
        assert value['status'] == 'active'
        assert value['query_performance_factor'] == {'active': True, 'scaling_factor': 4}
        assert value['search']['search-workers'] == 6
        assert value['sched_policy'] == 'mnp' and value['conns'] == 32
        assert value['eviction_policy'] == 'noeviction' and value['tls_mode'] == 'enabled'
        assert value['memory_size'] == 4 * 1024**3
        assert value['shards_count'] == 1 and not value['replication'] and not value.get('bigstore')
        assert value['data_persistence'] == 'aof' and value['aof_policy'] == 'appendfsync-always'
        return {**{k: value[k] for k in ('version', 'query_performance_factor',
                'data_persistence', 'aof_policy', 'shards_count', 'replication',
                'eviction_policy', 'sched_policy', 'conns', 'memory_size', 'tls_mode')},
                'search_workers': 6, 'flex': False}

    def physical():
        output = subprocess.check_output(['docker', 'exec', container,
                 '/opt/redislabs/bin/shard-cli', '--master', 'bdb:' + str(uid),
                 '--', 'CONFIG', 'GET', 'appendonly', 'appendfsync'], text=True).split()
        assert output[output.index('appendonly') + 1] == 'yes'
        assert output[output.index('appendfsync') + 1] == 'always'
        return {'appendonly': 'yes', 'appendfsync': 'always'}

    module_version = 10 if args.module == 'base' else 11
    entry = next(v for v in client.module_list()
                 if v.get(b'name', v.get('name')) in (b'arrow', 'arrow'))
    assert entry.get(b'ver', entry.get('ver')) == module_version
    artifact = root / ('module-base' if args.module == 'base' else 'module-new') / 'redis-arrow.zip'
    with zipfile.ZipFile(artifact) as archive:
        names = [n for n in archive.namelist() if n.endswith('.so')]
        assert len(names) == 1
        library_hash = hashlib.sha256(archive.read(names[0])).hexdigest()
    listing = subprocess.check_output(['docker', 'exec', container,
              '/opt/redislabs/bin/shard-cli', '--master', 'bdb:' + str(uid),
              '--', 'MODULE', 'LIST'], text=True)
    tokens = [line.split(': ', 1)[-1].strip().strip('"') for line in listing.splitlines()]
    start = next(i for i in range(len(tokens)-1) if tokens[i] == 'name' and tokens[i+1] == 'arrow')
    end = next((i for i in range(start+1, len(tokens)) if tokens[i] == 'name'), len(tokens))
    section = tokens[start:end]
    loaded_hash = subprocess.check_output(['docker', 'exec', container, 'sha256sum',
                  section[section.index('path') + 1]], text=True).split()[0]
    assert loaded_hash == library_hash
    resources = json.loads(subprocess.check_output(['docker', 'inspect', container], text=True))[0]['HostConfig']
    assert resources['CpusetCpus'] == '0-3'
    assert resources['Memory'] == resources['MemorySwap'] == 16 * 1024**3
    arms = args.arm or ['baseline', 'merged']
    assert len(set(arms)) == len(arms)
    output = root / ('merged-' + args.phase + '.json')
    assert not output.exists(), 'refusing to overwrite a prior campaign'
    result = {'phase': args.phase, 'host': args.host_label, 'complete': False,
              'started_utc': dt.datetime.now(dt.timezone.utc).isoformat(),
              'server': 'Redis Software RAM, verified active 4x QPF',
              'module_version': module_version,
              'module_revision': pins['baseline_module' if args.module == 'base' else 'module'],
              'module_library_sha256': library_hash, 'loaded_library_sha256': loaded_hash,
              'source_pins': pins,
              'binaries_sha256': {arm: hashlib.sha256((root / (arm+'-tests')).read_bytes()).hexdigest() for arm in arms},
              'controller_sha256': hashlib.sha256(Path(__file__).read_bytes()).hexdigest(),
              'client_os': platform.system(), 'client_architecture': platform.machine(),
              'route': 'Linux loopback via Docker published port; verified TLS/hostname',
              'resources': {'server_cpus': '0-3', 'server_limit_gib': 16,
                            'client_cpus': '4-7', 'client_limit_gib': 4, 'swap': False},
              'preflight': gate(), 'native_aof_preflight': physical(), 'trials': []}

    def save():
        output.write_text(json.dumps(result, indent=2) + '\n')

    uri = 'rediss://default:' + urllib.parse.quote(cfg['password'], safe='') + '@localhost:6379/0'
    env = dict(os.environ, REDIS_URI=uri, REDIS_SNAPSHOT_URI=uri, SSL_CERT_FILE=ca,
               REDIS_RETAINED_TLS_CA_FILE=ca, REDIS_RETAINED_CONTROL_PERSISTENCE='guaranteed')
    cells = ([('wide', 2048, c, arm) for c in (3, 13, 32, 64, 105) for arm in arms] +
             [('topk', n, 1, arm) for n in (8192, 100000) for arm in arms] +
             [('typed', 10000, c, arm) for c in (3, 105) for arm in arms])
    if args.smoke:
        cells = [(shape, n, c, arm) for shape, n, c in
                 [('wide', 128, 105), ('topk', 10000, 1), ('typed', 10000, 3)] for arm in arms]
    save()
    for repeat in (range(1) if args.smoke else range(-1, 7)):
        order = list(cells)
        random.Random(76211 + repeat).shuffle(order)
        for shape, rows, columns, arm in order:
            gate()
            client.flushdb()
            for index in client.execute_command('FT._LIST'):
                client.execute_command('FT.DROPINDEX', index)
            trial_file = root / 'merged-last.json'
            trial_file.unlink(missing_ok=True)
            extra = {'REDIS_ARROW_THREE_QUERY_PROFILE': str(trial_file),
                     'REDIS_ARROW_THREE_SHAPE': shape, 'REDIS_ARROW_THREE_ROWS': str(rows),
                     'REDIS_ARROW_THREE_COLUMNS': str(columns)}
            test = 'TestArrowThreeQueryProfile'
            if shape == 'typed':
                test = 'TestArrowThreeTypedProfile'
                extra = {'REDIS_ARROW_THREE_TYPED_PROFILE': str(trial_file),
                         'REDIS_SOURCE_INSERT_COLUMNS': str(columns), 'REDIS_SOURCE_INSERT_TAGGED': 'true'}
            with (root / ('campaign-' + args.phase + '-private.log')).open('ab') as log:
                subprocess.run([str(root / (arm+'-tests')), '-test.run=^'+test+'$',
                                '-test.count=1', '-test.v', '-test.timeout=300s'],
                               env=dict(env, **extra), stdout=log, stderr=log, check=True, timeout=320)
            trial = json.loads(trial_file.read_text())
            assert trial['validated'] and trial['rows'] == rows and trial['columns'] == columns
            for key in ('commandstats_before', 'commandstats_after'):
                trial.pop(key, None)
            if 'metrics' in trial:
                trial['metrics'] = {k: v for k, v in trial['metrics'].items() if v}
            trial.update(shape=shape, arm=arm, repeat=repeat, warmup=repeat == -1, profile='fastest')
            if arm == 'merged':
                if shape == 'topk':
                    assert trial['metrics']['segment_topk_pages'] > 0
                    assert trial['metrics']['segment_topk_input_rows'] == rows
                if shape == 'typed':
                    assert trial['commands'].get('arrow.hinsert.typed.if') == 79
            result['trials'].append(trial)
            save()
            print(json.dumps({k: trial[k] for k in ('shape', 'rows', 'columns', 'arm', 'repeat', 'seconds')}), flush=True)
    result.update(postflight=gate(), native_aof_postflight=physical(), complete=True,
                  completed_utc=dt.datetime.now(dt.timezone.utc).isoformat())
    save()


if __name__ == '__main__':
    main()
