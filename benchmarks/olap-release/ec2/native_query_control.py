"""Run a balanced native-library query control on one owned, preloaded EC2 host.

Invoke through the controller only after verifying ownership and idle services.
Paths/configuration and complete worker records remain private; summary.json is
an allowlisted receipt. It supplements, never replaces, the full suite passes.
"""
import argparse
import hashlib
import json
import math
import os
import re
from pathlib import Path
import shutil
import statistics
import subprocess

ORDER = ('baseline', 'changed', 'changed', 'baseline') * 2


def checked_record(record, library_hash):
    if record['redis_worker']['provenance']['redis_library']['sha256'] != library_hash:
        raise ValueError('native control library mismatch')
    for engine in ('duckdb', 'redis'):
        worker = record[engine+'_worker']
        if (record[engine+'_status'] != 'ok' or record[engine+'_validated_executions'] != 4
                or worker['returncode'] != 0 or worker['oom_kills_delta'] != 0
                or worker['status_artifact'] != 'ok'):
            raise ValueError('incomplete native control validation')
        provenance = worker['provenance']
        if provenance['process_cpu_affinity'] != [4, 5, 6, 7] or provenance['client_cgroup_memory_max_bytes'] != 8 << 30:
            raise ValueError('native control resource mismatch')
        artifacts = record[engine+'_result_artifacts']
        if set(artifacts) != {'0','1','2','3'} or any(a['bytes'] <= 0 or not re.fullmatch('[0-9a-f]{64}',a['sha256']) for a in artifacts.values()):
            raise ValueError('missing native control result artifacts')
        samples = record[engine+'_seconds']
        if len(samples) != 3 or not all(math.isfinite(t) and t > 0 for t in samples):
            raise ValueError('invalid native control timing')
    return {k: record[k] for k in ('query', 'rows', 'redis_seconds', 'redis_median_seconds',
                                  'duckdb_seconds', 'duckdb_median_seconds',
                                  'redis_result_artifacts', 'duckdb_result_artifacts',
                                  'redis_validated_executions', 'duckdb_validated_executions')}


def run(root, baseline_revision, changed_revision, query, label="native-query-control"):
    if not re.fullmatch(r'[a-z0-9][a-z0-9-]{0,39}', label):
        raise ValueError('invalid native control label')
    cfg = json.loads((root/'config.json').read_text());repo = root/'source'
    suite, prefix = cfg['suite'], cfg['prefix']
    if suite not in ('tpch', 'tpcds') or not query.isdigit():
        raise ValueError('select a numeric TPC-H/TPC-DS query')
    def command(*args, **kwargs):
        return subprocess.check_output([str(a) for a in args], text=True, **kwargs).strip()
    for suffix in ('prepare', 'run', 'profile', 'memory'):
        if subprocess.run(['systemctl', 'is-active', '--quiet', prefix+'-'+suffix]).returncode == 0:
            raise ValueError('owned fixture still busy')
    libraries = {'baseline': root/'harness-before-changed/libadbc_driver_redis.so',
                 'changed': repo/'go/build/libadbc_driver_redis.so'}
    revisions = {'baseline': baseline_revision, 'changed': changed_revision}
    hashes = {}
    for mode, library in libraries.items():
        info = command(root/'go/bin/go', 'version', '-m', library)
        if 'vcs.revision='+revisions[mode] not in info or 'vcs.modified=false' not in info:
            raise ValueError('native control source/clean-build mismatch')
        hashes[mode] = hashlib.sha256(library.read_bytes()).hexdigest()
    output = root/label;output.mkdir(exist_ok=False)
    sql = root/'results'/suite/'queries'/(query+'.sql')
    source_hash = hashlib.sha256(sql.read_bytes()).hexdigest()
    pid = command('docker', 'inspect', '-f', '{{.State.Pid}}', prefix+'-redis-software-1')
    def preflight():
        subprocess.run(['nsenter', '-t', pid, '-n', str(root/'venv/bin/python'),
                        str(root/'ec2/export.py'), str(root)], check=True, stdout=subprocess.DEVNULL)
        return json.loads((root/'public-export'/suite/'redis-postflight.json').read_text())
    before = preflight();records = []
    for ordinal, mode in enumerate(ORDER):
        case = output/(str(ordinal)+'-'+mode);folder = case/suite
        (folder/'queries').mkdir(parents=True)
        shutil.copy2(sql, folder/'queries'/sql.name)
        metadata = json.loads((root/'results'/suite/'metadata.json').read_text())
        metadata['driver_library']['sha256'] = hashes[mode]
        (folder/'metadata.json').write_text(json.dumps(metadata))
        for directory in (case, folder, folder/'queries'):
            os.chown(directory, 1000, 1000)
        args = ['docker', 'run', '--rm', '--user', '1000:1000', '--network', 'container:'+prefix+'-redis-software-1',
                '--cpuset-cpus', '4-7', '--memory', '8g', '--memory-swap', '8g', '-v', str(root)+':'+str(root), '-w', str(repo)]
        for key, value in {'HOME': '/tmp', 'SSL_CERT_FILE': str(repo/'go/build/test-tls/ca.pem'),
                           'REDIS_ADBC_LIBRARY': str(libraries[mode]), 'REDIS_RETAINED_CONTROL_PERSISTENCE': 'guaranteed',
                           'GOMAXPROCS': '4', 'QUERY_FARM_TELEMETRY_OPT_OUT': '1', 'TMPDIR': str(root/'private')}.items():
            args += ['-e', key+'='+value]
        args += [prefix+'-client', str(root/'venv/bin/python'), '-u', 'benchmarks/olap-release/run.py', suite,
                 '--scale-factor', '0.1', '--private', str(root/'private'), '--output', str(case), '--query', query]
        with (case/'private.log').open('w') as log:
            subprocess.run(args, stdout=log, stderr=subprocess.STDOUT, check=True)
        rows = [json.loads(line) for line in (folder/'queries.jsonl').read_text().splitlines()]
        if len(rows) != 1:
            raise ValueError('native control query count mismatch')
        record = checked_record(rows[0], hashes[mode]);record.update(mode=mode, ordinal=ordinal)
        records.append(record)
    after = preflight()
    if len({r['rows'] for r in records}) != 1:
        raise ValueError('native control row counts differ')
    totals = {mode: statistics.median(r['redis_median_seconds'] for r in records if r['mode'] == mode) for mode in libraries}
    result = {'method': {'suite': suite, 'query': query, 'order': list(ORDER), 'driver_revisions': revisions,
                         'native_library_sha256': hashes, 'query_sha256': source_hash,
                         'allocator': 'C Arrow; native ADBC library', 'fresh_client_containers': True,
                         'engines': ['duckdb', 'redis'], 'warmups_per_case_engine': 1, 'timed_repeats_per_case_engine': 3,
                         'client_cpu_set': '4-7', 'client_memory_limit_bytes': 8 << 30,
                         'diagnostics': 'same warm-up diagnostics as the primary native harness; no Go CPU/allocation/PING profilers'},
              'limits': ['Balanced ABBA blocks on one preloaded host, not randomized statistical inference.',
                         'Case medians contain three timed executions; do not treat nested samples as independent hosts.',
                         'Selected-query control only; primary all-suite/four-product coverage is reported separately.'],
              'preflight': before, 'postflight': after, 'records': records, 'validated_executions': len(records)*8,
              'redis_median_of_case_medians_seconds': totals,
              'redis_time_change_percent': (totals['changed']/totals['baseline']-1)*100}
    (output/'summary.json').write_text(json.dumps(result, indent=2, allow_nan=False)+'\n')


if __name__ == '__main__':
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--root', type=Path, required=True)
    p.add_argument('--baseline-revision', required=True);p.add_argument('--changed-revision', required=True)
    p.add_argument('--query', default='1')
    p.add_argument('--label', default='native-query-control')
    a = p.parse_args();run(a.root.resolve(), a.baseline_revision, a.changed_revision, a.query, a.label)
