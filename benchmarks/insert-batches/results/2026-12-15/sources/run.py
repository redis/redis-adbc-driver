"""Destructive insert-batch sweep: use only externally verified exclusive Software fixtures."""
import argparse
import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import random
import subprocess
import sys
import zipfile

sys.path.insert(0, str(Path(__file__).resolve().parents[1]/'copy-hset'))
import benchmark as base


def main():
    ap=argparse.ArgumentParser(description=__doc__)
    ap.add_argument('--root',type=Path,required=True)
    ap.add_argument('--phase',choices=('sweep','final','smoke'),required=True)
    ap.add_argument('--host',choices=('A','B'),required=True)
    ap.add_argument('--confirm-exclusive-fixture',action='store_true',required=True)
    a=ap.parse_args();root=a.root
    cfg=json.loads((root/'config.json').read_text());pins=json.loads((root/'source-pins.json').read_text())
    target=base.RedisTarget(cfg)
    cid=(root/'container-id-private').read_text().strip()
    def native(*args):
        return subprocess.check_output(['docker','exec',cid,'/opt/redislabs/bin/shard-cli','--master','bdb:'+str(cfg['database_uid']),'--',*args],text=True)
    def gate():
        v=target.gate();v['search']={'search-workers':v['search']['search-workers']}
        state=native('CONFIG','GET','appendonly','appendfsync').split()
        assert state[state.index('appendonly')+1]=='yes' and state[state.index('appendfsync')+1]=='always'
        v['native_aof']={'appendonly':'yes','appendfsync':'always'}
        return v
    def library():
        with zipfile.ZipFile(root/'module-new/redis-arrow.zip') as z:
            names=[n for n in z.namelist() if n.endswith('.so')];assert len(names)==1
            packaged=hashlib.sha256(z.read(names[0])).hexdigest()
        tokens=[line.split(': ',1)[-1].strip().strip('"') for line in native('MODULE','LIST').splitlines()]
        start=next(i for i in range(len(tokens)-1) if tokens[i]=='name' and tokens[i+1]=='arrow')
        end=next((i for i in range(start+1,len(tokens)) if tokens[i]=='name'),len(tokens));section=tokens[start:end]
        assert int(section[section.index('ver')+1])==12
        loaded=subprocess.check_output(['docker','exec',cid,'sha256sum',section[section.index('path')+1]],text=True).split()[0]
        assert loaded==packaged
        return {'packaged_sha256':packaged,'loaded_sha256':loaded,'module_version':12}
    resources=json.loads(subprocess.check_output(['docker','inspect',cid]))[0]['HostConfig']
    assert resources['CpusetCpus']=='0-3' and resources['Memory']==resources['MemorySwap']==16*1024**3
    assert not json.loads(subprocess.check_output(['docker','inspect','insert-batch-builder']))[0]['State']['Running']
    assert sorted(os.sched_getaffinity(0))==[4,5,6,7]
    relative=next(line.split('::',1)[1] for line in Path('/proc/self/cgroup').read_text().splitlines() if line.startswith('0::'))
    cgroup=Path('/sys/fs/cgroup')/relative.lstrip('/')
    assert (cgroup/'memory.max').read_text().strip()=='4294967296' and (cgroup/'memory.swap.max').read_text().strip()=='0'
    caps=['128','256','512','1024','2048','4096','8192'] if a.phase=='sweep' else ['128','auto']
    if a.phase=='smoke':caps=['128','1024']
    limits=target.r.execute_command('ARROW.HINSERT.LIMITS','probe:{source_profile}:canary')
    assert limits[0]==1 and limits[2:]==[1<<20,65536]
    if a.phase in ('sweep','smoke'):assert limits[1]==8192
    output=root/('batches-'+a.phase+'.json');assert not output.exists()
    result={'phase':a.phase,'host':a.host,'complete':False,'started_utc':dt.datetime.now(dt.timezone.utc).isoformat(),
        'source_pins':pins,'helper_sha256':hashlib.sha256((Path(__file__).parent/'benchmark.py').read_bytes()).hexdigest(),'controller_sha256':hashlib.sha256(Path(__file__).read_bytes()).hexdigest(),
        'binary_sha256':hashlib.sha256((root/'merged-tests').read_bytes()).hexdigest(),
        'module_preflight':library(),'limits':limits,'preflight':gate(),
        'resources':{'server_cpus':'0-3','server_limit_gib':16,'client_cpus':'4-7','client_limit_gib':4,'swap':False},
        'probe':'Independent verified-TLS native GET client, same hash tag/shard, 200 Hz during ExecuteUpdate',
        'trials':[]}
    base.save(output,result)
    import urllib.parse
    uri='rediss://default:'+urllib.parse.quote(cfg['password'],safe='')+'@localhost:6379/0'
    env=dict(os.environ,REDIS_URI=uri,REDIS_SNAPSHOT_URI=uri,SSL_CERT_FILE=cfg['ca'],REDIS_RETAINED_TLS_CA_FILE=cfg['ca'],REDIS_RETAINED_CONTROL_PERSISTENCE='guaranteed',GOMAXPROCS='4')
    repeats=range(1) if a.phase=='smoke' else range(-1,7)
    for repeat in repeats:
        cells=[(columns,cap) for columns in (3,105) for cap in caps];random.Random(74135+repeat).shuffle(cells)
        for columns,cap in cells:
            gate()
            for index in target.r.execute_command('FT._LIST'):target.r.execute_command('FT.DROPINDEX',index)
            target.r.flushdb()
            trial_file=root/'batch-last.json';trial_file.unlink(missing_ok=True)
            extra=dict(REDIS_ARROW_THREE_TYPED_PROFILE=str(trial_file),REDIS_SOURCE_INSERT_COLUMNS=str(columns),REDIS_SOURCE_INSERT_TAGGED='true',REDIS_SOURCE_INSERT_BATCH_ROWS=cap,REDIS_SOURCE_INSERT_PROBE='1')
            with (root/('batches-'+a.phase+'-private.log')).open('ab') as log:
                subprocess.run([str(root/'merged-tests'),'-test.run=^TestArrowThreeTypedProfile$','-test.count=1','-test.v','-test.timeout=300s'],env=dict(env,**extra),stdout=log,stderr=log,check=True,timeout=320)
            v=json.loads(trial_file.read_text());assert v['validated'] and v['rows']==10000 and v['columns']==columns and v['probe_ns']
            assert v['insert_batch_rows']==cap and v['indexes']=='all public fields, created before timing'
            assert v['commands']['arrow.hinsert.typed.if']>0
            if cap=='128':assert v['commands']['arrow.hinsert.typed.if']==79
            for name in ('commandstats_before','commandstats_after'):v.pop(name,None)
            v.update(repeat=repeat,warmup=repeat==-1,profile='fastest')
            result['trials'].append(v);base.save(output,result)
            print(json.dumps({'repeat':repeat,'columns':columns,'cap':cap,'seconds':v['seconds'],'commands':v['commands']['arrow.hinsert.typed.if'],'probes':len(v['probe_ns'])}),flush=True)
    result.update(complete=True,postflight=gate(),module_postflight=library(),completed_utc=dt.datetime.now(dt.timezone.utc).isoformat())
    result['client_memory_events']=dict(line.split() for line in (cgroup/'memory.events').read_text().splitlines());assert int(result['client_memory_events']['oom_kill'])==0
    assert not json.loads(subprocess.check_output(['docker','inspect',cid]))[0]['State']['OOMKilled']
    base.save(output,result)

if __name__=='__main__':main()
