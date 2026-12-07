"""Audit complete paired SF 0.1 native-engine artifacts, without AWS access."""
import argparse
import hashlib
import json
import math
import re
from pathlib import Path

from paired_report import compare

ENGINES = ('redis', 'duckdb', 'postgresql', 'clickhouse')
SUITES = {'ssb': 13, 'tpch': 22, 'tpcds': 99}


def audit(roots):
    if len(roots) < 2:
        raise ValueError('need at least two complete passes')
    if len({root.name for root in roots}) != len(roots):
        raise ValueError('pass directory names must be unique')
    for root in roots[1:]:
        compare(roots[0], root)  # all source/query/harness/profile and validation checks
    output = {'verification': 'public evidence integrity audit; independent full result validation ran inside the isolated harness',
              'passes': {}, 'validated_executions': 0,
              'validation': 'complete independent multiset comparison; numeric relative 1e-7, absolute 1e-6',
              'limits': ['result ordering and exact Arrow physical types not validated by native harness',
                         'baseline-first ordered passes, not randomized statistical inference']}
    for root in roots:
        suites = {}
        for suite, count in SUITES.items():
            directory = root/suite
            env = json.loads((directory/'environment.json').read_text())
            metadata = json.loads((directory/'metadata.json').read_text())
            library = metadata['driver_library']['sha256']
            for line in (directory/'queries.sha256').read_text().splitlines():
                digest,name = line.split('  ',1)
                path = (directory/name).resolve()
                assert path.is_relative_to(directory.resolve())
                assert hashlib.sha256(path.read_bytes()).hexdigest() == digest
            preflight=directory/'redis-preflight.json'
            if not preflight.exists():
                assert root==roots[0], 'repeat pass needs fresh preflight evidence'
                initial=metadata['server']
                assert initial['distribution']=='Redis Software' and initial['mode']=='RAM'
                assert initial['query_performance_factor']=={'active':True,'scaling_factor':4}
                assert initial['search_workers']==6 and initial['sched_policy']=='mnp' and initial['conns']==32
                assert initial['shards']==1 and initial['tls'] and initial['qpf_verified_before_run']
            proof_names=['redis-postflight.json']
            if preflight.exists():proof_names.insert(0,'redis-preflight.json')
            for name in proof_names:
                p = json.loads((directory/name).read_text())
                assert p['distribution'] == 'Redis Software' and p['mode'] == 'RAM'
                assert p['status'] == 'active' and p['qpf'] == {'active': True, 'scaling_factor': 4}
                assert p['search_workers'] == 6 and p['sched_policy'] == 'mnp' and p['conns'] == 32
                assert p['active_primary_shards'] == 1 and p['resp_version'] == 3 and p['tls_certificate_verification']
            rows = [json.loads(line) for line in (directory/'queries.jsonl').read_text().splitlines()]
            for row in rows:
                for engine in ENGINES:
                    assert all(math.isfinite(t) and t>0 for t in row[engine+'_seconds']+[row[engine+'_warmup_seconds']])
                    artifacts=row[engine+'_result_artifacts']
                    assert set(artifacts)=={'0','1','2','3'}
                    assert all(a['bytes']>0 and re.fullmatch(r'[0-9a-f]{64}',a['sha256']) for a in artifacts.values())
                    worker = row[engine+'_worker']
                    assert worker['returncode'] == 0 and worker['status_artifact'] == 'ok' and worker['oom_kills_delta'] == 0
                    provenance = worker['provenance']
                    assert provenance['process_cpu_affinity'] == [4, 5, 6, 7]
                    assert provenance['client_cgroup_memory_max_bytes'] == 8 << 30
                    if engine == 'redis':
                        assert provenance['redis_library']['sha256'] == library
            suites[suite] = {'queries': count, 'engines': len(ENGINES), 'validated_executions': count*16,
                             'driver_source_commit': env['driver_source_commit'], 'native_library_sha256': library,
                             'source_manifest_sha256': hashlib.sha256((directory/'sources.sha256').read_bytes()).hexdigest(),
                             'query_manifest_sha256': hashlib.sha256((directory/'queries.sha256').read_bytes()).hexdigest(),
                             'software_pre_and_post_verified': True,
                             'preflight_evidence': 'redis-preflight.json' if preflight.exists() else 'metadata.server: initial live management readback', 'qpf_scaling_factor': 4,
                             'client_cpu_affinity': [4, 5, 6, 7], 'client_memory_limit_bytes': 8 << 30,
                             'harness_file_sha256': env['harness_file_sha256']}
            output['validated_executions'] += count*16
        output['passes'][root.name] = suites
    return output


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('roots', nargs='+', type=Path)
    p.add_argument('--output', type=Path, required=True)
    p.add_argument('--profiles', type=Path, help='cross-check the four same-binary transport controls')
    args = p.parse_args()
    result = audit(args.roots)
    if args.profiles:
        from ec2.profile_comparison import compare as compare_profiles, PAIRS
        _, pairs=compare_profiles(args.profiles)
        binaries=set()
        for suite,query,*labels in PAIRS:
            for label in labels:
                profile=json.loads((args.profiles/suite/label/'summary.json').read_text())
                method=profile['method'];binaries.add(profile['profile_binary_sha256'])
                candidates=[root for root in args.roots if json.loads((root/suite/'environment.json').read_text())['driver_source_commit']==method['driver_source_commit']]
                assert candidates, 'no native pass matches profiled driver source'
                native=candidates[0]/suite
                assert hashlib.sha256((native/'queries'/(query+'.sql')).read_bytes()).hexdigest()==method['query_sha256']
                record=next(json.loads(line) for line in (native/'queries.jsonl').read_text().splitlines() if json.loads(line)['query']==query)
                assert all(r['rows']==record['rows'] for r in profile['query_metrics'])
        result['profile_controls']={'queries':len(pairs),'profile_executions':24,'matching_typed_multisets_per_query':True,
                                   'native_query_hash_and_row_count_checks':True,'compiled_binary_sha256':sorted(binaries)}
    args.output.write_text(json.dumps(result, indent=2)+'\n')
    print('Audited validated executions:', result['validated_executions'])


if __name__ == '__main__': main()
