"""Audit two-host batching trials and select the predeclared safe fastest default."""
import argparse
from collections import defaultdict
import hashlib
import json
import math
from pathlib import Path
import statistics

CAPS=('128','256','512','1024','2048','4096','8192')


def quantile(values,q):
    values=sorted(values)
    return values[math.ceil(q*len(values))-1]


def audit(root,phase):
    out=[];journals=[]
    for host in ('a','b'):
        j=json.loads((root/(phase+'-'+host+'.json')).read_text());journals.append(j)
        build=json.loads((root/('build-'+phase+'-'+host+'.json')).read_text())
        assert build['pins']==j['source_pins'] and build['driver_tree_matches_frozen_index']
        assert build['test_binary_sha256']==j['binary_sha256']
        assert build['module_proof']['module_source_tree']==j['source_pins']['module_tree']
        assert build['module_proof']['loaded_sha256']==j['module_preflight']['loaded_sha256']
        assert any('142 passed; 0 failed; 8 ignored;' in line for line in build['rust_results'])
        assert hashlib.sha256((root/(phase+'-driver.patch')).read_bytes()).hexdigest()==j['source_pins']['driver_patch_sha256']
        caps=CAPS if phase=='sweep' else ('128','auto')
        assert j['complete'] and len(j['trials'])==len(caps)*2*8
        assert hashlib.sha256((root/'sources/run.py').read_bytes()).hexdigest()==j['controller_sha256']
        assert hashlib.sha256((root/'sources/benchmark.py').read_bytes()).hexdigest()==j['helper_sha256']
        assert j['limits'][0]==1 and j['limits'][2:]==[1<<20,65536]
        if phase=='sweep':assert j['limits'][1]==8192
        assert j['resources']=={'server_cpus':'0-3','server_limit_gib':16,'client_cpus':'4-7','client_limit_gib':4,'swap':False}
        for boundary in ('preflight','postflight'):
            v=j[boundary]
            assert v['query_performance_factor']=={'active':True,'scaling_factor':4}
            assert v['search']=={'search-workers':6} and v['sched_policy']=='mnp' and v['conns']==32
            assert v['memory_size']==4*1024**3 and v['data_persistence']=='aof' and v['aof_policy']=='appendfsync-always'
            assert v['native_aof']=={'appendonly':'yes','appendfsync':'always'}
            assert not v['replication'] and v['shards_count']==1
        assert j['module_preflight']==j['module_postflight']
        assert j['module_preflight']['module_version']==12
        assert j['module_preflight']['loaded_sha256']==j['module_preflight']['packaged_sha256']
        assert int(j['client_memory_events']['oom_kill'])==0
        grouped=defaultdict(dict)
        for v in j['trials']:
            assert v['validated'] and v['rows']==10000 and math.isfinite(v['seconds']) and v['seconds']>0 and v['profile']=='fastest'
            assert v['indexes']=='all public fields, created before timing' and v['tagged']
            assert v['warmup']==(v['repeat']==-1) and v['probe_ns'] and all(n>0 for n in v['probe_ns'])
            commands=v['commands']['arrow.hinsert.typed.if'];assert 1<=commands<=79
            if v['insert_batch_rows']=='128':assert commands==79
            key=v['columns'],v['insert_batch_rows'];assert v['repeat'] not in grouped[key];grouped[key][v['repeat']]=v
        assert set(grouped)=={(cols,cap) for cols in (3,105) for cap in caps}
        for (cols,cap),samples in sorted(grouped.items()):
            assert sorted(samples)==list(range(-1,7));values=[samples[i] for i in range(7)];ns=[n for v in values for n in v['probe_ns']]
            seconds=statistics.median(v['seconds'] for v in values)
            out.append({'host':host.upper(),'columns':cols,'cap':cap,'seconds':seconds,
                'min_seconds':min(v['seconds'] for v in values),'max_seconds':max(v['seconds'] for v in values),
                'commands_median':statistics.median(v['commands']['arrow.hinsert.typed.if'] for v in values),
                'probe_samples':len(ns),'probe_p50_ms':quantile(ns,.5)/1e6,'probe_p99_ms':quantile(ns,.99)/1e6,'probe_max_ms':max(ns)/1e6,
                'admissible':quantile(ns,.99)<=100e6 and max(ns)<=250e6,'samples':7})
    assert journals[0]['source_pins']==journals[1]['source_pins']
    assert json.loads((root/('build-'+phase+'-a.json')).read_text())['module_source_sha256']==json.loads((root/('build-'+phase+'-b.json')).read_text())['module_source_sha256']
    for cell in out:
        baseline=next(v for v in out if v['host']==cell['host'] and v['columns']==cell['columns'] and v['cap']=='128')
        cell['speedup']=baseline['seconds']/cell['seconds']
    return out,journals


def main():
    ap=argparse.ArgumentParser();ap.add_argument('directory',type=Path);args=ap.parse_args();root=args.directory
    cells,journals=audit(root,'sweep');choices=[]
    for cap in CAPS:
        values=[v for v in cells if v['cap']==cap]
        choices.append({'cap':int(cap),'admissible':all(v['admissible'] for v in values),
                        'geometric_mean_seconds':statistics.geometric_mean(v['seconds'] for v in values)})
    allowed=[v for v in choices if v['admissible']]
    equivalent_safe=all(v['admissible'] for v in choices if v['cap'] in (4096,8192))
    if not equivalent_safe:allowed=[v for v in allowed if v['cap'] not in (4096,8192)]
    selected=min(allowed,key=lambda v:(v['geometric_mean_seconds'],v['cap']))['cap'] if allowed else 128
    # Live appends preserve 4096-row validation windows; these ceilings are
    # structurally equivalent, so 8192 cannot earn a larger live default.
    if selected==8192:selected=4096
    if selected==4096:
        assert all(v['admissible'] for v in cells if v['cap'] in ('4096','8192')), 'equivalent live class failed latency bounds'
        assert all(next(v['commands_median'] for v in cells if v['host']==host and v['columns']==cols and v['cap']=='4096')==next(v['commands_median'] for v in cells if v['host']==host and v['columns']==cols and v['cap']=='8192') for host in ('A','B') for cols in (3,105))
    result={'sweep_trials':224,'sweep_measured':196,'sweep_discarded_warmups':28,
            'live_validation_window_rows':4096,'latency_bounds_ms':{'p99':100,'maximum':250},'selected_default_rows':selected,'choices':choices,'sweep_cells':cells,
            'source_pins':journals[0]['source_pins']}
    if (root/'final-a.json').exists() and (root/'final-b.json').exists():
        final,receipts=audit(root,'final');assert all(j['limits'][1]==selected for j in receipts)
        result.update(final_trials=64,final_measured=56,final_discarded_warmups=8,final_cells=final,final_source_pins=receipts[0]['source_pins'])
        result['automatic_default_passed_latency_bounds']=all(v['admissible'] for v in final if v['cap']=='auto')
        for cell in final:
            if cell['cap']=='auto':
                reference=next(v for v in cells if v['host']==cell['host'] and v['columns']==cell['columns'] and v['cap']==str(selected))
                assert cell['commands_median']==reference['commands_median']
        verification=json.loads((root/'verification.json').read_text())
        for proof in verification:
            receipt=receipts[0 if proof['host']=='A' else 1]
            assert proof['verified_active_4x_qpf'] and len(proof['software_tests'])==24
            assert proof['test_binary_sha256']==receipt['binary_sha256']
            assert not proof['server_oom_killed'] and proof['server_memory_events']['oom_kill']==0
    (root/'summary.json').write_text(json.dumps(result,indent=2)+'\n')
    print('Selected default:',selected)
    for cell in cells:
        print(cell['host'],cell['columns'],cell['cap'],f"{cell['seconds']:.6f}s {cell['speedup']:.3f}x p99={cell['probe_p99_ms']:.3f}ms max={cell['probe_max_ms']:.3f}ms safe={cell['admissible']}")

if __name__=='__main__':main()
