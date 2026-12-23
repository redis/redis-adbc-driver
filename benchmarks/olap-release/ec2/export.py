"""Export only public benchmark evidence from an owned, completed suite.

Run in the Software server's network namespace. Credentials/configuration,
source data, private typed results, API replies and operational logs stay local.
"""
import base64
import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import platform
import shutil
import ssl
import subprocess
import sys
import tarfile
import urllib.request
from importlib.metadata import version


def export(root):
    cfg = json.loads((root / 'config.json').read_text())
    suite, prefix = cfg['suite'], cfg['prefix']
    private, repo = root / 'private', root / 'source'
    source = root / 'results' / suite
    records = [json.loads(x) for x in (source / 'queries.jsonl').read_text().splitlines()]
    expected = {'ssb': 13, 'tpch': 22, 'tpcds': 99}[suite]
    if len(records) != expected or len({r['query'] for r in records}) != expected:
        raise ValueError('suite is incomplete or has duplicate query records')
    target = root / 'public-export' / suite
    target.mkdir(parents=True, exist_ok=True)
    for name in ('metadata.json', 'queries.jsonl', 'events.jsonl'):
        shutil.copy2(source / name, target / name)
    if (source / 'redis-preflight.json').exists():
        shutil.copy2(source / 'redis-preflight.json', target / 'redis-preflight.json')
    shutil.copytree(source / 'queries', target / 'queries', dirs_exist_ok=True)
    def digest(path):
        h = hashlib.sha256()
        with path.open('rb') as f:
            while data := f.read(1024 * 1024): h.update(data)
        return h.hexdigest()
    (target / 'queries.sha256').write_text('\n'.join(digest(f)+'  '+str(f.relative_to(target))
                                                 for f in sorted((target/'queries').rglob('*.sql')))+'\n')
    auth = 'Basic ' + base64.b64encode(('admin@example.com:' + cfg['credentials']['admin']).encode()).decode()
    url = 'https://localhost:9443/v1/bdbs/1'
    def api(suffix):
        request = urllib.request.Request(url+suffix, headers={'Authorization': auth})
        with urllib.request.urlopen(request, context=ssl._create_unverified_context(), timeout=30) as reply:
            return json.load(reply)
    r = api('?fields=status,query_performance_factor,search,sched_policy,conns,memory_size,version,shards_count,eviction_policy,bigstore')
    assert r['status']=='active' and r['query_performance_factor']['active'] and r['query_performance_factor']['scaling_factor']==4
    assert r['search']['search-workers']==6 and r['sched_policy']=='mnp' and r['conns']==32
    assert not r.get('bigstore') and r['eviction_policy']=='noeviction'
    masters = [s for s in api('/shards') if s['role']=='master']
    assert len(masters)==r['shards_count'] and all(s['status']=='active' for s in masters)
    import redis
    connection = json.loads((private/'connection.json').read_text())
    client = redis.Redis.from_url(connection['uri'],protocol=3,decode_responses=True,
                                 ssl_ca_certs=str(repo/'go/build/test-tls/ca.pem'))
    assert client.execute_command('HELLO',3)['proto']==3
    proof={'captured_utc':dt.datetime.now(dt.timezone.utc).isoformat(),'distribution':'Redis Software',
           'mode':'RAM','version':r['version'],'status':r['status'],'qpf':r['query_performance_factor'],
           'search_workers':6,'sched_policy':'mnp','conns':32,'memory_size':r['memory_size'],
           'eviction_policy':r['eviction_policy'],'active_primary_shards':len(masters),
           'resp_version':3,'tls_certificate_verification':True}
    if cfg.get('arrow_scan'):
        config = json.loads((root/'arrow-build'/'redis-arrow.config.json').read_text())
        assert config['module_name'] == 'arrow' and config['version'] in (4, 5, 6, 7, 8, 9, 10)
        commands = client.execute_command('COMMAND', 'INFO', 'ARROW.HMGET')
        assert isinstance(commands, dict) and 'arrow.hmget' in commands
        compute_enabled = cfg['arrow_scan'].get('compute', False) if isinstance(cfg['arrow_scan'], dict) else False
        if compute_enabled:
            commands = client.execute_command('COMMAND', 'INFO', 'ARROW.HASHCOMPUTE')
            assert isinstance(commands, dict) and 'arrow.hashcompute' in commands
        if config['version'] >= 7:
            commands = client.execute_command('COMMAND', 'INFO', 'ARROW.HASHAGGREGATE')
            assert isinstance(commands, dict) and 'arrow.hashaggregate' in commands
            proof['arrow_hashaggregate_registered'] = True
        if config['version'] >= 8:
            commands = client.execute_command('COMMAND', 'INFO', 'ARROW.HASHAGGREGATE.BULK')
            assert isinstance(commands, dict) and 'arrow.hashaggregate.bulk' in commands
            proof['arrow_hashaggregate_bulk_registered'] = True
        if config['version'] >= 9:
            commands = client.execute_command('COMMAND', 'INFO', 'ARROW.HASHFILTER')
            assert isinstance(commands, dict) and 'arrow.hashfilter' in commands
            proof['arrow_hashfilter_registered'] = True
        proof.update(arrow_module_version=config['semantic_version'],
                     arrow_module_sha256=digest(root/'arrow-build'/'redis_arrow.so'),
                     arrow_driver_patch_sha256=digest(root/'driver.patch') if (root/'driver.patch').is_file() else None,
                     redis_backend=connection.get('db_kwargs', {}).get('adbc.redis.backend', 'native'),
                     arrow_compute_enabled=compute_enabled)
        if isinstance(cfg['arrow_scan'], dict) and cfg['arrow_scan'].get('profile'):
            assert config['version'] >= 10
            # The Software proxy may omit module CONFIG and INFO fields.
            # Record available counters without treating absent readback as disabled.
            module_info = client.info('arrow_hash_reads')
            module_flags = ('direct_enabled', 'predicate_first_enabled', 'join_cache_enabled')
            live_flags = {flag: module_info['arrow_hash_reads_' + flag] for flag in module_flags
                          if 'arrow_hash_reads_' + flag in module_info}
            assert all(value == 1 for value in live_flags.values())
            proof['arrow_module_optimizations'] = live_flags or None
            # COMMAND INFO returns a null entry for an unregistered command.
            # Read the raw entries because redis-py's callback assumes none are null.
            client.set_response_callback('COMMAND', lambda response: response)
            entries = client.execute_command('COMMAND', 'INFO', 'ARROW.SEGMENT.STAR', 'ARROW.SEGMENT.STAR.FUSEDPLAN',
                                              'ARROW.SEGMENT.COHORT', 'ARROW.SEGMENT.STAR.JOINPLAN', 'ARROW.HASHFILTER.BITMAP',
                                              'ARROW.SEGMENT.TABLEJOIN.PLAN', 'ARROW.SEGMENT.TABLEJOIN',
                                              'ARROW.SEGMENT.TABLEJOIN.MULTIPLAN', 'ARROW.SEGMENT.GROUPFILTER',
                                              'ARROW.SEGMENT.TABLEJOIN.PLAN.V2', 'ARROW.SEGMENT.GROUPCOUNT',
                                              'ARROW.SEGMENT.TABLEJOIN.PLAN.V3', 'ARROW.SEGMENT.KEYSET',
                                              'ARROW.SEGMENT.TABLEJOIN.PLAN.V4', 'ARROW.SEGMENT.TABLEJOIN.PLAN.V5',
                                              'ARROW.SEGMENT.KEYWITNESS')
            commands = {entry[0].lower() for entry in entries if entry is not None}
            expected = {'arrow.segment.star', 'arrow.segment.star.fusedplan', 'arrow.segment.cohort',
                        'arrow.segment.star.joinplan', 'arrow.hashfilter.bitmap'}
            assert expected <= commands
            table_join = {'arrow.segment.tablejoin.plan', 'arrow.segment.tablejoin'}
            observed_table_join = table_join & commands
            if observed_table_join:
                assert table_join == observed_table_join
            if 'arrow.segment.tablejoin.multiplan' in commands:
                assert observed_table_join == table_join
                expected.add('arrow.segment.tablejoin.multiplan')
            if 'arrow.segment.groupfilter' in commands:
                expected.add('arrow.segment.groupfilter')
            if 'arrow.segment.tablejoin.plan.v2' in commands:
                expected.add('arrow.segment.tablejoin.plan.v2')
            if 'arrow.segment.groupcount' in commands:
                expected.add('arrow.segment.groupcount')
            expected |= commands & {'arrow.segment.tablejoin.plan.v3', 'arrow.segment.keyset',
                                    'arrow.segment.tablejoin.plan.v4', 'arrow.segment.tablejoin.plan.v5',
                                    'arrow.segment.keywitness'}
            proof['arrow_performance_commands'] = sorted(expected | observed_table_join)
        if isinstance(cfg['arrow_scan'], dict):
            proof['arrow_module_source_commit'] = cfg['arrow_scan'].get('module_revision')
        coverage = []
        for record in records:
            scans = record.get('redis_arrow_scans', [])
            for scan in scans:
                assert scan['command'] == 'ARROW.HMGET' and 0 <= scan['pages'] <= scan['rows']
            validated = record['redis_status'] == 'ok' and [scan['repeat'] for scan in scans] == list(range(4))
            coverage.append({'query': record['query'], 'status': record['redis_status'],
                             'scans': scans,
                             'verified': validated and all(
                                 sum(scan.get(key, 0) for key in ('pages', 'hgetall_pages', 'compute_pages',
                                     'managed_segment_pages', 'managed_star_pages', 'managed_cohort_pages', 'managed_table_join_probe_pages')) > 0
                                 for scan in scans),
                             'compute_verified': validated and all(
                                 sum(scan.get(key, 0) for key in ('compute_pages', 'managed_segment_pages',
                                     'managed_star_pages', 'managed_cohort_pages', 'managed_table_join_probe_pages')) > 0 for scan in scans)})
        (target/'arrow-scans.json').write_text(json.dumps(coverage,indent=2)+'\n')
    (target/'redis-postflight.json').write_text(json.dumps(proof,indent=2)+'\n')
    def run(*args): return subprocess.check_output(args,text=True).strip()
    servers={}
    for label,name in [('redis',prefix+'-redis-software-1'),('postgresql',prefix+'-pg'),('clickhouse',prefix+'-ch')]:
        item=json.loads(run('docker','inspect',name))[0]
        image=json.loads(run('docker','image','inspect',item['Config']['Image']))[0]
        servers[label]={'cpu_set':item['HostConfig']['CpusetCpus'],'memory_limit_bytes':item['HostConfig']['Memory'],
                        'memory_and_swap_limit_bytes':item['HostConfig']['MemorySwap'],
                        'image':item['Config']['Image'],'image_digests':image.get('RepoDigests',[])}
    import duckdb
    with duckdb.connect(str(private/(suite+'-sf0.1.duckdb')),read_only=True) as db:
        counts={t:db.execute('SELECT COUNT(*) FROM "'+t+'"').fetchone()[0] for (t,) in db.execute('SHOW TABLES').fetchall()}
    environment={'driver_source_commit':run('git','-c','safe.directory='+str(repo),'-C',str(repo),'rev-parse','HEAD'),
                 'host':{'instance_type':cfg.get('instance_type','m7g.2xlarge'),'region':cfg['region'],
                         'vcpus':os.cpu_count(),'architecture':platform.machine(),'platform':platform.platform(),
                         'physical_memory_bytes':os.sysconf('SC_PHYS_PAGES')*os.sysconf('SC_PAGE_SIZE')},
                 'servers':servers,'source_tables':counts,
                 'packages':{p:version(p) for p in ['duckdb','pyarrow','adbc-driver-manager','adbc-driver-postgresql',
                                                   'clickhouse-connect','sqlglot','psycopg','redis']},
                 'harness_file_sha256':{p:digest(repo/'benchmarks/olap-release'/p) for p in
                                       ['run.py','isolation.py','ordering.py','supervise.py','comparison_adapters.py','diagnostics.py','flex_compaction.py']}}
    (target/'environment.json').write_text(json.dumps(environment,indent=2)+'\n')
    sources=[private/(suite+'-sf0.1.duckdb')]
    if suite=='ssb': sources+=sorted((private/'ssb-dbgen').glob('*.tbl'))
    (target/'sources.sha256').write_text('\n'.join(digest(f)+'  '+str(f.relative_to(private)) for f in sources)+'\n')
    archive=root/'public-export.tar.gz'
    with tarfile.open(archive,'w:gz') as tar: tar.add(target,arcname=suite)
    encoded=base64.b64encode(archive.read_bytes())
    (root/'public-export.b64').write_bytes(encoded)
    return {'suite':suite,'encoded_bytes':len(encoded),'encoded_sha256':hashlib.sha256(encoded).hexdigest()}


if __name__=='__main__':
    print(json.dumps(export(Path(sys.argv[1]))))
