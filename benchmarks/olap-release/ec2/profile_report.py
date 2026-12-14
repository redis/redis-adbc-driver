"""Collect whitelisted numeric profile evidence from a completed owned fixture.

Raw pprof, generated commands and execution diagnostics remain private.
"""
import argparse
import json
from pathlib import Path
import re

if __package__:
    from .runner import REPO, clients, command, verify_owned
else:
    from runner import REPO, clients, command, verify_owned


def collect_script(host, label, wait=False):
    source = r'''
import hashlib,json,pathlib,re,subprocess,time
root=pathlib.Path(ROOT);out=root/('profile-'+LABEL)
def active():return subprocess.run(['systemctl','is-active','--quiet',PREFIX+'-profile']).returncode==0
if WAIT:
 deadline=time.monotonic()+540
 while active():
  if time.monotonic()>deadline:raise TimeoutError('profile wait deadline')
  time.sleep(2)
assert not active(),'profile still active'
assert subprocess.check_output(['systemctl','show',PREFIX+'-profile','-p','Result','--value'],text=True).strip()=='success','profile failed'
text=(out/'run.sh.log').read_text()
assert '\nPASS\n' in text and '--- FAIL:' not in text,'incomplete profile tests'
records=[]
for line in text.splitlines():
 at=line.find('{"allocated_bytes"')
 if at>=0:
  value=json.loads(line[at:]);records.append(value)
method=json.loads((out/'method.json').read_text())
assert len(records)==method['profile_repeats'],'missing profile repetitions'
allowed=['rows','typed_multiset_sha256','elapsed_seconds','allocated_bytes','allocations','gcs','gc_pause_ns',
 'client_user_cpu_seconds','client_system_cpu_seconds','ping_samples','ping_errors','ping_p50_seconds',
 'ping_p95_seconds','ping_p99_seconds','ping_max_seconds','redis_commands','redis_pipeline_executions',
 'redis_hmget_commands','redis_fcall_ro_commands','connection_read_bytes','connection_written_bytes','redis_round_trip_worker_seconds']
records=[{k:v for k,v in row.items() if k in allowed} for row in records]
assert len({r['typed_multiset_sha256'] for r in records})==1
before=json.loads((out/'server-before.json').read_text());after=json.loads((out/'server-after.json').read_text())
def cpu(v):return {k:int(n) for k,n in (line.split() for line in v['cpu.stat'].splitlines())}
a,b=cpu(after),cpu(before)
server={'cpu_'+k.removesuffix('_usec')+'_seconds_delta':(a[k]-b[k])/1e6 for k in ['usage_usec','user_usec','system_usec']}
server.update(memory_current_before=int(before['memory.current']),memory_current_after=int(after['memory.current']),lifetime_memory_peak_after=int(after['memory.peak']))
# pprof top includes only symbol-level attribution. Refuse unexpected paths/identifiers.
tops={name:(out/(name+'.txt')).read_text() for name in ['cpu-top','alloc-top']}
for text in tops.values():
 assert not re.search(r'\b(?:i-|vol-|sg-|subnet-)[0-9a-f]{8,}\b|rediss?://|/opt/|/tmp/|password',text,re.I),'private material in top report'
print(json.dumps({'method':method,'profile_binary_sha256':hashlib.sha256((out/'query.test').read_bytes()).hexdigest(),
 'query_metrics':records,'server_cgroup':server,'top_reports':tops}))
'''
    for name, value in {'ROOT':host['root'], 'PREFIX':host['prefix'], 'LABEL':label,'WAIT':wait}.items():
        source=re.sub(r'\b'+name+r'\b',lambda _:repr(value),source)
    return "python3 - <<'PY'\n"+source+"\nPY"


def main():
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument('--private',type=Path,required=True)
    p.add_argument('--suite',choices=['tpch','tpcds'],required=True)
    p.add_argument('--label',required=True)
    p.add_argument('--output',type=Path,required=True)
    p.add_argument('--wait',action='store_true',help='wait up to nine minutes for the owned profile service')
    args=p.parse_args()
    if not re.fullmatch(r'[a-z0-9-]{1,48}',args.label):p.error('invalid label')
    private=args.private.resolve()
    if private.is_relative_to(REPO):p.error('private state must be outside repository')
    state=json.loads((private/'state.json').read_text());ec2,ssm=clients(state['config']['region']);verify_owned(ec2,state)
    host=next(h for h in state['hosts'] if h['suite']==args.suite)
    data=json.loads(command(ssm,host,collect_script(host,args.label,args.wait),private))
    output=args.output/args.suite/args.label;output.mkdir(parents=True,exist_ok=False)
    for name,text in data.pop('top_reports').items():(output/(name+'.txt')).write_text(text)
    (output/'summary.json').write_text(json.dumps(data,indent=2)+'\n')
    print('Collected sanitized profile:',args.suite,args.label)


if __name__=='__main__':main()
