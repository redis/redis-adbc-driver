"""Profile or repeat queries on an owned, completed SF 0.1 EC2 fixture.

Uses runner.py private ownership state. Never provisions/reloads data. Collect
each pass with runner.py before repeating; previous host results are retained.
"""
import argparse
import base64
import json
from pathlib import Path
import re
import shlex

from runner import REPO, clients, command, verify_owned


def launch(host, action, label, revision, profile_test):
    root, prefix = host['root'], host['prefix']
    # Inputs are controller-owned; use shell quoting for every path/value.
    code = r'''
import base64,json,os,pathlib,shlex,subprocess,sys
root=pathlib.Path(ROOT);prefix=PREFIX;label=LABEL;action=ACTION
repo=root/'source';cfg=json.loads((root/'config.json').read_text())
def run(*args,**kwargs):return subprocess.check_output(args,text=True,**kwargs).strip()
for unit in [prefix+'-prepare',prefix+'-run',prefix+'-profile']:
 if subprocess.run(['systemctl','is-active','--quiet',unit]).returncode==0:raise RuntimeError('owned fixture still busy')
records=[json.loads(x) for x in (root/'results'/cfg['suite']/'queries.jsonl').read_text().splitlines()]
assert len(records)=={'ssb':13,'tpch':22,'tpcds':99}[cfg['suite']]
for r in records:
 for engine in ['redis','duckdb','postgresql','clickhouse']:
  assert r[engine+'_status']=='ok' and r[engine+'_validated_executions']==4
pid=run('docker','inspect','-f','{{.State.Pid}}',prefix+'-redis-software-1')
# Fresh independent QPF/TLS/RESP3 readback before any profile or query rerun.
subprocess.run(['nsenter','-t',pid,'-n',str(root/'venv/bin/python'),str(root/'ec2/export.py'),str(root)],check=True,stdout=subprocess.DEVNULL)
out=root/('profile-'+label)
if action=='profile':
 assert not out.exists(),'profile label exists'
 out.mkdir();test=repo/'go/olap_query_profile_test.go';original=test.read_bytes() if test.exists() else None
 test.write_bytes(base64.b64decode(PROFILE_TEST))
 commands=['#!/bin/bash','set -euo pipefail','export PATH='+shlex.quote(str(root/'go/bin'))+':$PATH',
  'export GOCACHE='+shlex.quote(str(root/'go-cache')),'export GOMODCACHE='+shlex.quote(str(root/'go-mod-cache')),
  'cd '+shlex.quote(str(repo/'go')),'go test -c -o '+shlex.quote(str(out/'query.test'))+' .']
 connection=json.loads((root/'private/connection.json').read_text())
 args=['docker','run','--rm','--user','1000:1000','--network','container:'+prefix+'-redis-software-1',
  '--cpuset-cpus','4-7','--memory','8g','--memory-swap','8g','-v',str(root)+':'+str(root)]
 env={'REDIS_URI':connection['uri'],'SSL_CERT_FILE':str(repo/'go/build/test-tls/ca.pem'),
  'REDIS_RETAINED_CONTROL_PERSISTENCE':'guaranteed','GOMAXPROCS':'4',
  'REDIS_OLAP_PROFILE_SQL_FILE':str(root/'results'/cfg['suite']/'queries/1.sql')}
 for k,v in env.items():args+=['-e',k+'='+v]
 args+=[prefix+'-client',str(out/'query.test'),'-test.run=^TestOLAPQueryProfile$',
  '-test.v','-test.count=1','-test.cpuprofile='+str(out/'cpu.pprof'),
  '-test.memprofile='+str(out/'alloc.pprof'),'-test.memprofilerate=4096']
 commands+=['chmod 755 '+shlex.quote(str(out/'query.test')),'chown -R 1000:1000 '+shlex.quote(str(out)),shlex.join(args)]
 # Restore only the temporary profiling test, including on failure.
 restore='rm -f '+shlex.quote(str(test)) if original is None else 'printf %s '+shlex.quote(base64.b64encode(original).decode())+' | base64 -d > '+shlex.quote(str(test))
 commands.insert(2,'trap '+shlex.quote(restore)+' EXIT')
 commands+=['go tool pprof -top -nodecount=30 '+shlex.quote(str(out/'query.test'))+' '+shlex.quote(str(out/'cpu.pprof'))+' > '+shlex.quote(str(out/'cpu-top.txt')),
  'go tool pprof -top -alloc_space -nodecount=30 '+shlex.quote(str(out/'query.test'))+' '+shlex.quote(str(out/'alloc.pprof'))+' > '+shlex.quote(str(out/'alloc-top.txt'))]
 script=out/'run.sh';unit=prefix+'-profile'
else:
 old=root/('results-before-'+label);assert not old.exists(),'rerun label exists'
 # Existing exports must be collected before this changes source provenance.
 overlay=root/('harness-before-'+label);overlay.mkdir()
 names=['run.py','isolation.py','supervise.py','comparison_adapters.py','diagnostics.py','flex_compaction.py']
 for name in names:(overlay/name).write_bytes((repo/'benchmarks/olap-release'/name).read_bytes())
 # The bootstrap deliberately overlays this exact harness on a frozen driver.
 # Preserve it, including untracked adapter files, before switching revisions.
 subprocess.run(['git','-C',str(repo),'stash','push','--include-untracked','-m','owned-benchmark-harness-'+label,'--',
  *['benchmarks/olap-release/'+name for name in names]],check=True,stdout=subprocess.DEVNULL)
 subprocess.run(['git','-C',str(repo),'fetch','origin',REVISION],check=True,stdout=subprocess.DEVNULL)
 subprocess.run(['git','-C',str(repo),'checkout','--detach',REVISION],check=True,stdout=subprocess.DEVNULL)
 assert run('git','-C',str(repo),'rev-parse','HEAD')==REVISION
 for name in names:(repo/'benchmarks/olap-release'/name).write_bytes((overlay/name).read_bytes())
 commands=['#!/bin/bash','set -euo pipefail','export PATH='+shlex.quote(str(root/'go/bin'))+':$PATH',
  'export GOCACHE='+shlex.quote(str(root/'go-cache')),'export GOMODCACHE='+shlex.quote(str(root/'go-mod-cache')),
  'make -C '+shlex.quote(str(repo/'go'))+' build']
 (root/'results').rename(old);(root/'results').mkdir();os.chown(root/'results',1000,1000)
 text=(root/'run.sh').read_text();assert '--reuse-loaded' not in text
 script=root/('rerun-'+label+'.sh');commands.append(text.split('exec ',1)[1].strip()+' --reuse-loaded')
 unit=prefix+'-run'
script.write_text('\n'.join(commands)+'\n');script.chmod(0o700)
subprocess.run(['systemctl','reset-failed',unit],check=False,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
subprocess.run(['systemd-run','--unit',unit,'--property','StandardOutput=append:'+str(script)+'.log',
 '--property','StandardError=append:'+str(script)+'.log','/bin/bash',str(script)],check=True)
print(json.dumps({'suite':cfg['suite'],'action':action,'label':label,'started':True}))
'''
    for key, value in {'ROOT': root, 'PREFIX': prefix, 'LABEL': label, 'ACTION': action,
                       'REVISION': revision, 'PROFILE_TEST': profile_test}.items():
        # Replace identifier tokens only, before sending Python source.
        code = re.sub(r'\b' + key + r'\b', lambda _: repr(value), code)
    return "python3 - <<'PY'\n" + code + "\nPY"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('action', choices=['profile', 'rerun'])
    parser.add_argument('--private', type=Path, required=True)
    parser.add_argument('--suite', choices=['ssb', 'tpch', 'tpcds'])
    parser.add_argument('--label', required=True)
    parser.add_argument('--revision')
    args = parser.parse_args()
    if not re.fullmatch(r'[a-z0-9-]{1,48}', args.label):
        parser.error('label must contain lowercase letters, digits and hyphens')
    if args.action == 'rerun' and not re.fullmatch(r'[0-9a-f]{40}', args.revision or ''):
        parser.error('rerun requires a full pinned --revision')
    private = args.private.resolve()
    if private.is_relative_to(REPO):
        parser.error('private state must be outside the repository')
    state = json.loads((private/'state.json').read_text())
    ec2, ssm = clients(state['config']['region'])
    verify_owned(ec2, state)
    profile_test = base64.b64encode((REPO/'go/olap_query_profile_test.go').read_bytes()).decode()
    for host in state['hosts']:
        if args.suite and args.suite != host['suite']:
            continue
        if args.action == 'profile' and host['suite'] != 'tpch':
            continue
        print(command(ssm, host, launch(host, args.action, args.label, args.revision, profile_test), private))


if __name__ == '__main__':
    main()
