"""Allowlisted export after a complete run, inside the Software net namespace."""
import base64
import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import shutil
import ssl
import subprocess
import sys
from importlib.metadata import version
import tarfile
import urllib.request
from urllib.parse import quote


def export(root):
    cfg = json.loads((root / 'config.json').read_text())
    results = json.loads((root / 'work/results.json').read_text())
    assert results['status'] == 'complete' and not results['failures']
    assert results['metadata']['driver_source_commit'] == cfg['driver_revision']
    repo = root / 'source'
    assert not subprocess.check_output(['git', '-C', str(repo), 'status', '--porcelain'], text=True).strip()
    auth = 'Basic ' + base64.b64encode(('admin@example.com:' + cfg['credentials']['admin']).encode()).decode()
    def api(suffix):
        request = urllib.request.Request('https://localhost:9443/v1/bdbs/1' + suffix,
                                         headers={'Authorization': auth})
        with urllib.request.urlopen(request, context=ssl._create_unverified_context(), timeout=30) as response:
            return json.load(response)
    db = api('?fields=status,query_performance_factor,search,sched_policy,conns,memory_size,version,shards_count,eviction_policy,bigstore')
    assert db['status'] == 'active' and not db.get('bigstore')
    assert db['query_performance_factor'] == {'active': True, 'scaling_factor': 4}
    assert db['search']['search-workers'] == 6 and db['sched_policy'] == 'mnp' and db['conns'] == 32
    assert db['memory_size'] == 4294967296 and db['eviction_policy'] == 'noeviction'
    primaries = [s for s in api('/shards') if s['role'] == 'master']
    assert len(primaries) == db['shards_count'] == 1 and all(s['status'] == 'active' for s in primaries)
    import redis
    client = redis.Redis.from_url('rediss://default:' + quote(cfg['credentials']['redis'], safe='') +
        '@localhost:12000/0?protocol=3', ssl_ca_certs=str(repo / 'go/build/test-tls/ca.pem'),
        decode_responses=True)
    with client:
        assert client.execute_command('HELLO', 3)['proto'] == 3
        assert client.dbsize() == 0 and not client.execute_command('FT._LIST')
    target = root / 'public-export'
    target.mkdir(exist_ok=True)
    shutil.copyfile(root / 'work/results.json', target / 'results.json')
    shutil.copyfile(root / 'private/server.json', target / 'server-preflight.json')
    proof = {'captured_utc': dt.datetime.now(dt.timezone.utc).isoformat(),
             'distribution': 'Redis Software', 'mode': 'RAM', 'status': db['status'],
             'redis_version': db['version'], 'qpf': db['query_performance_factor'],
             'search_workers': 6, 'routing': 'mnp', 'connections': 32,
             'database_memory_bytes': db['memory_size'], 'eviction_policy': 'noeviction',
             'active_primary_shards': 1, 'resp_version': 3,
             'tls_certificate_and_hostname_verified': True, 'database_verified_empty': True}
    def write(name, value):
        (target / name).write_text(json.dumps(value, indent=2, allow_nan=False) + '\n')
    write('server-postflight.json', proof)
    container = json.loads(subprocess.check_output(
        ['docker', 'inspect', cfg['prefix'] + '-redis-software-1'], text=True))[0]
    limits = container['HostConfig']
    assert limits['CpusetCpus'] == '0-3'
    assert limits['Memory'] == limits['MemorySwap'] == 17179869184
    image = json.loads(subprocess.check_output(
        ['docker', 'image', 'inspect', container['Config']['Image']], text=True))[0]
    write('environment.json', {'driver_source_commit': cfg['driver_revision'],
        'instance_type': cfg.get('instance_type', 'm7g.2xlarge'),
        'host_architecture': platform.machine(), 'host_platform': platform.platform(),
        'host_logical_cpus': os.cpu_count(), 'python_version': sys.version,
        'packages': {p: version(p) for p in ['pyarrow', 'adbc-driver-manager', 'redis', 'hiredis', 'requests', 'urllib3']},
        'host_memory_bytes': os.sysconf('SC_PHYS_PAGES') * os.sysconf('SC_PAGE_SIZE'),
        'server_cpu_set': limits['CpusetCpus'], 'server_memory_limit_bytes': limits['Memory'],
        'server_image': container['Config']['Image'], 'server_image_digests': image.get('RepoDigests', []),
        'client_cpu_set': results['metadata']['client_cpus'],
        'client_memory_limit_bytes': results['metadata']['client_memory_limit_bytes'],
        'source_fixture': 'Deterministic synthetic v1, 100K x 105; original private November 18 bytes not reused',
        'comparison_to_november_18': 'Historical context only. Different fixture, host, source and server resource profile.'})
    module_version = re.search(r'github.com/redis/go-redis/v9\s+(\S+)', (repo / 'go/go.mod').read_text()).group(1)
    env = {**os.environ, 'GOCACHE': str(root / 'go-cache'), 'GOMODCACHE': str(root / 'go-mod-cache')}
    receipt = json.loads(subprocess.check_output([str(root / 'venv/bin/python'),
        str(root / 'dependency_proof.py'), '--repo', str(repo), '--library',
        str(repo / 'go/build/libadbc_driver_redis.so'), '--go', str(root / 'go/bin/go'),
        '--revision', cfg['driver_revision'], '--version', module_version], env=env, text=True))
    assert receipt['native_library_sha256'] == results['metadata']['driver_sha256']
    write('dependency-proof.json', receipt)
    archive = root / 'public-export.tar.gz'
    with tarfile.open(archive, 'w:gz') as out:
        out.add(target, arcname='current')
    encoded = base64.b64encode(archive.read_bytes())
    (root / 'public-export.b64').write_bytes(encoded)
    return {'encoded_bytes': len(encoded), 'encoded_sha256': hashlib.sha256(encoded).hexdigest()}


if __name__ == '__main__':
    print(json.dumps(export(Path(sys.argv[1]))))
