"""Bind selected native control receipts to complete worker records and libraries."""
import argparse
import hashlib
import json
from pathlib import Path
import statistics
import re

if __package__:
    from .native_query_control import ORDER, checked_record
else:
    from native_query_control import ORDER, checked_record


def audit(study, control='native-query-control'):
    if not re.fullmatch(r'[a-z0-9][a-z0-9-]{0,39}',control):
        raise ValueError('invalid native control folder')
    folder = study/control
    data = json.loads((folder/'summary.json').read_text());method = data['method'];suite = method['suite']
    if suite not in ('tpch', 'tpcds') or not isinstance(method['query'],str) or not method['query'].isdigit():
        raise ValueError('invalid native control query')

    if method['order'] != list(ORDER) or len(data['records']) != len(ORDER):
        raise ValueError('incomplete balanced control order')
    for mode in ('baseline', 'changed'):
        sql = study/mode/suite/'queries'/(method['query']+'.sql')
        if hashlib.sha256(sql.read_bytes()).hexdigest() != method['query_sha256']:
            raise ValueError('native control SQL differs from primary suite')
        proof = json.loads((study/mode/suite/'dependency-proof.json').read_text())
        if (proof['driver_source_commit'] != method['driver_revisions'][mode]
                or proof['native_library_sha256'] != method['native_library_sha256'][mode]):
            raise ValueError('control dependency/source binding differs')
    rows = [];reference_hashes = []
    for ordinal, mode in enumerate(ORDER):
        name = str(ordinal)+'-'+mode+'.json'
        raw = (folder/'records'/name).read_bytes()
        if hashlib.sha256(raw).hexdigest() != method['raw_record_sha256'][name]:
            raise ValueError('native control record digest mismatch')
        record = json.loads(raw)
        for engine in ('redis', 'duckdb'):
            if statistics.median(record[engine+'_seconds']) != record[engine+'_median_seconds']:
                raise ValueError('native control median differs from timed samples')
        clean = checked_record(record, method['native_library_sha256'][mode]);clean.update(mode=mode, ordinal=ordinal)
        if clean != data['records'][ordinal] or record['query'] != method['query']:
            raise ValueError('native control summary differs from validated record')
        rows.append(record['rows'])
        reference_hashes.append({a['sha256'] for a in record['duckdb_result_artifacts'].values()})
    if len(set(rows)) != 1 or data['validated_executions'] != len(ORDER)*8:
        raise ValueError('control result counts differ')
    for phase in ('preflight', 'postflight'):
        p = data[phase]
        if not (p['distribution']=='Redis Software' and p['mode']=='RAM' and p['status']=='active'
                and p['qpf']=={'active':True,'scaling_factor':4} and p['search_workers']==6
                and p['sched_policy']=='mnp' and p['conns']==32 and p['active_primary_shards']==1
                and p['resp_version']==3 and p['tls_certificate_verification'] and p['eviction_policy']=='noeviction'):
            raise ValueError('native control Software proof differs')
    medians = {mode:statistics.median(r['redis_median_seconds'] for r in data['records'] if r['mode']==mode) for mode in ('baseline','changed')}
    if medians != data['redis_median_of_case_medians_seconds']:
        raise ValueError('control aggregate timing differs')
    if abs(data['redis_time_change_percent']-(medians['changed']/medians['baseline']-1)*100)>1e-9:
        raise ValueError('control timing change differs')
    return {'native_control_cases':len(ORDER),'validated_executions':len(ORDER)*8,
            'redis_validated_executions':len(ORDER)*4,'reference_validated_executions':len(ORDER)*4,
            'actual_worker_resources_and_library_hashes_checked':True,'primary_suite_SQL_identity_checked':True,'all_worker_exits_successful_without_oom':True,
            'Software_RAM_4x_QPF_TLS_RESP3_verified_before_after':True,
            'shared_reference_result_artifact_sha256':sorted(set.intersection(*reference_hashes)),
            'driver_revisions':method['driver_revisions'],'native_library_sha256':method['native_library_sha256'],
            'raw_record_sha256':method['raw_record_sha256']}


if __name__=='__main__':
    p=argparse.ArgumentParser(description=__doc__);p.add_argument('study',type=Path);p.add_argument('--control',default='native-query-control')
    a=p.parse_args();result=audit(a.study,a.control)
    (a.study/a.control/'audit.json').write_text(json.dumps(result,indent=2)+'\n')
    print('Audited selected native control outputs:',result['validated_executions'])
