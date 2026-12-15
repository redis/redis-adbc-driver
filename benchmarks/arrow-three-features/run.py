"""Arrow module/driver test binaries on one exclusively owned Software fixture.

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
    parser.add_argument('--role', choices=('baseline','candidate'), required=True)
    parser.add_argument('--smoke', action='store_true')
    parser.add_argument('--wide-only', action='store_true')
    parser.add_argument('--phase', default='')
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
    result = {'server': 'Redis Software RAM, one primary/no replica, verified active 4x QPF',
              'role':args.role, 'trials':[], 'complete':False}
    assert not args.phase or all(c.isalnum() or c=='-' for c in args.phase)
    output = root / ('arrow-three-smoke.json' if args.smoke else 'arrow-three'+('-'+args.phase if args.phase else '')+'.json')
    def save(): output.write_text(json.dumps(result,indent=2)+'\n')
    uri='rediss://default:'+urllib.parse.quote(cfg['password'],safe='')+'@localhost:6379/0'
    env=dict(os.environ,REDIS_URI=uri,REDIS_SNAPSHOT_URI=uri,SSL_CERT_FILE=cfg['ca'],REDIS_RETAINED_TLS_CA_FILE=cfg['ca'],REDIS_RETAINED_CONTROL_PERSISTENCE='guaranteed')
    arms=['candidate'] if args.smoke else (['baseline'] if args.role=='baseline' else ['baseline','candidate'])
    result['binaries_sha256']={arm:hashlib.sha256((root/(arm+'-tests')).read_bytes()).hexdigest() for arm in arms}
    container=(root/'container-id-private').read_text().strip()
    docker=json.loads(subprocess.check_output(['docker','inspect',container],text=True))[0]
    assert docker['HostConfig']['CpusetCpus']=='0-3'
    assert docker['HostConfig']['Memory']==16*1024**3 and docker['HostConfig']['MemorySwap']==16*1024**3
    result['cpu_memory']={'server_cpus':'0-3','server_limit_gib':16,'client_cpus':'4-7','client_limit_gib':4,'swap':False}
    mods=client.module_list()
    module=next(v for v in mods if v.get(b'name',v.get('name')) in (b'arrow','arrow'))
    version=module.get(b'ver',module.get('ver'));assert version==(10 if args.role=='baseline' else 11)
    result['module_version']=version
    artifact=root/('module-base' if args.role=='baseline' else 'module-new')/'redis-arrow.zip'
    import zipfile
    with zipfile.ZipFile(artifact) as z:
        libraries=[name for name in z.namelist() if name.endswith('.so')];assert len(libraries)==1
        result['module_binary_sha256']=hashlib.sha256(z.read(libraries[0])).hexdigest()
    result['preflight']=gate('aof');assert physical('aof')
    cells=[('wide',2048,c,arm) for c in (3,13,32,64,105) for arm in arms]+[('topk',n,1,arm) for n in (8192,100000) for arm in arms]+[('typed',10000,c,arm) for c in (3,105) for arm in arms]
    if args.wide_only: cells=[('wide',2048,c,arm) for c in (3,13,32,64,105) for arm in arms]
    if args.smoke: cells=[('wide',128,105,'candidate'),('topk',10000,1,'candidate'),('typed',10000,3,'candidate')]
    for repeat in (range(1) if args.smoke else range(-1,7)):
        order=list(cells);random.Random(76211+repeat).shuffle(order)
        for shape,rows,columns,arm in order:
            gate('aof')
            client.flushdb()
            for index in client.execute_command('FT._LIST'): client.execute_command('FT.DROPINDEX',index)
            trial_file=root/'arrow-three-last.json';trial_file.unlink(missing_ok=True)
            extra={'REDIS_ARROW_THREE_QUERY_PROFILE':str(trial_file),'REDIS_ARROW_THREE_SHAPE':shape,'REDIS_ARROW_THREE_ROWS':str(rows),'REDIS_ARROW_THREE_COLUMNS':str(columns)}
            test='TestArrowThreeQueryProfile'
            if shape=='typed':
                test='TestArrowThreeTypedProfile'
                extra={'REDIS_ARROW_THREE_TYPED_PROFILE':str(trial_file),'REDIS_SOURCE_INSERT_COLUMNS':str(columns),'REDIS_SOURCE_INSERT_TAGGED':'true'}
            with (root/'arrow-three-test-private.log').open('ab') as log:
                subprocess.run([str(root/(arm+'-tests')),'-test.run=^'+test+'$','-test.count=1','-test.v','-test.timeout=300s'],env=dict(env,**extra),stdout=log,stderr=log,check=True,timeout=320)
            trial=json.loads(trial_file.read_text());assert trial['validated']
            trial.update(shape=shape,rows=rows,columns=columns,arm=arm,repeat=repeat,warmup=repeat==-1,profile='fastest')
            result['trials'].append(trial);save()
            print(json.dumps({k:trial[k] for k in ('shape','rows','columns','arm','repeat','seconds')}),flush=True)
    result['postflight']=gate('aof');assert physical('aof');result['complete']=True;save()
if __name__=='__main__':main()
