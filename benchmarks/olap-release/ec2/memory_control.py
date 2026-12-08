"""Supplemental client-memory controls on completed owned SF 0.1 fixtures.

One fresh client container/process per query execution. This never changes the
original source checkout, native timings, six-file harness or CPU profile test.
"""
import argparse
import base64
import json
import math
import os
from pathlib import Path
import re
from statistics import median

if __package__:
    from .runner import REPO, clients, command, verify_owned
else:
    from runner import REPO, clients, command, verify_owned

QUERIES = {'tpch': ['1', '9'], 'tpcds': ['4', '76']}
PINS = ('baseline', 'changed')
METRICS = ('heap_alloc_before_bytes', 'heap_alloc_after_fetch_bytes', 'heap_alloc_post_gc_bytes',
           'sampled_heap_alloc_peak_bytes', 'heap_samples', 'process_rss_before_bytes',
           'process_rss_after_fetch_bytes', 'process_lifetime_peak_rss_bytes',
           'process_proc_status_hwm_before_bytes', 'process_proc_status_hwm_after_fetch_bytes',
           'process_rusage_peak_rss_bytes',
           *('client_cgroup_' + when + '_' + name + '_bytes'
             for when in ('before', 'after_fetch') for name in ('current', 'peak', 'max')))


def require(ok, reason):
    if not ok:
        raise ValueError(reason)


def identity(value, size):
    require(isinstance(value, str) and re.fullmatch('[0-9a-f]{' + str(size) + '}', value), 'invalid identity')
    return value


def validate(data, profiles):
    """Return only public, checked fields and bind results to primary profiles."""
    m = data['method']; suite = m['suite']; require(suite in QUERIES, 'invalid suite')
    method = {k: identity(m[k], 40) for k in ('baseline_source_commit', 'changed_source_commit')}
    require(method['baseline_source_commit'] != method['changed_source_commit'], 'identical revisions')
    method.update(suite=suite, memory_test_sha256=identity(m['memory_test_sha256'], 64),
                  binary_sha256={mode: identity(m['binary_sha256'][mode], 64) for mode in PINS},
                  query_sha256={q: identity(m['query_sha256'][q], 64) for q in QUERIES[suite]})
    expected = {'fresh_client_process': True, 'repeats': 3, 'heap_sample_interval_ms': 10,
                'client_cpu_set': '4-7', 'client_memory_limit_bytes': 8 << 30,
                'allocator': 'Go Arrow', 'profilers_ping_diagnostics': False, 'telemetry_disabled': True,
                'query_workers': 4, 'query_worker_budget': 4, 'hash_batch_reads': False,
                'rss_measurement': 'Linux proc-status VmRSS/VmHWM, same-snapshot pairs; ru_maxrss separate'}
    require(all(type(m[k]) is type(v) and m[k] == v for k, v in expected.items()), 'memory method/resources differ')
    method.update(expected)
    proofs = {}
    for phase in ('preflight', 'postflight'):
        p = data[phase]
        fields = {'distribution': 'Redis Software', 'mode': 'RAM', 'status': 'active',
                  'qpf': {'active': True, 'scaling_factor': 4}, 'search_workers': 6,
                  'sched_policy': 'mnp', 'conns': 32, 'active_primary_shards': 1,
                  'resp_version': 3, 'tls_certificate_verification': True, 'eviction_policy': 'noeviction'}
        require(all(p[k] == v for k, v in fields.items()), 'Software RAM/TLS/4x QPF proof differs')
        proofs[phase] = fields
    records = []; seen = set()
    for r in data['records']:
        mode, q, trial = r['mode'], r['query_id'], r['repeat']
        require(mode in PINS and q in QUERIES[suite] and type(trial) is int and 0 <= trial < 3, 'invalid condition')
        key = mode, q, trial; require(key not in seen, 'duplicate execution'); seen.add(key)
        require(r['memory_control'] is True and r['goos'] == 'linux' and type(r['gomaxprocs']) is int and r['gomaxprocs'] == 4
                and r['client_cpu_allowed_list'] == '4-7', 'wrong memory test/platform/CPU allocation')
        record = {'mode': mode, 'query_id': q, 'repeat': trial, 'rows': r['rows'],
                  'memory_control': True, 'goos': 'linux', 'gomaxprocs': 4, 'client_cpu_allowed_list': '4-7',
                  'typed_multiset_sha256': identity(r['typed_multiset_sha256'], 64)}
        require(type(record['rows']) is int and record['rows'] >= 0, 'invalid row count')
        for k in METRICS:
            require(type(r[k]) is int and r[k] > 0, 'invalid byte count/sample count')
            record[k] = r[k]
        require(record['heap_samples'] >= 2 and record['sampled_heap_alloc_peak_bytes'] >=
                max(record['heap_alloc_before_bytes'], record['heap_alloc_after_fetch_bytes']), 'invalid sampled heap peak')
        for when in ('before', 'after_fetch'):
            require(record['process_proc_status_hwm_'+when+'_bytes'] >= record['process_rss_'+when+'_bytes'], 'invalid same-snapshot RSS high-water')
        require(record['process_lifetime_peak_rss_bytes'] == max(record['process_proc_status_hwm_before_bytes'],
                record['process_proc_status_hwm_after_fetch_bytes']), 'invalid proc-status peak')
        for when in ('before', 'after_fetch'):
            require(record['client_cgroup_' + when + '_max_bytes'] == 8 << 30, 'client cap differs')
            require(record['client_cgroup_' + when + '_peak_bytes'] >= record['client_cgroup_' + when + '_current_bytes'], 'invalid cgroup peak')
        require(record['client_cgroup_after_fetch_peak_bytes'] >= record['client_cgroup_before_peak_bytes'], 'cgroup peak decreased')
        elapsed = r['elapsed_seconds_instrumented']
        require(type(elapsed) in (float, int) and math.isfinite(elapsed) and elapsed > 0, 'invalid instrumented elapsed')
        record['elapsed_seconds_instrumented'] = elapsed
        primary = json.loads((Path(profiles) / suite / f'q{q}-{mode}' / 'summary.json').read_text())
        require(primary['method']['driver_source_commit'] == method[mode + '_source_commit'] and
                primary['method']['query_sha256'] == method['query_sha256'][q], 'primary source/query differs')
        require(all(x['rows'] == record['rows'] and x['typed_multiset_sha256'] == record['typed_multiset_sha256']
                    for x in primary['query_metrics']) and len(primary['query_metrics']) == 3, 'primary typed results differ')
        records.append(record)
    require(seen == {(m, q, n) for m in PINS for q in QUERIES[suite] for n in range(3)}, 'incomplete executions')
    return {'method': method, **proofs, 'records': records,
            'limits': ['sampled HeapAlloc peak is a 10ms lower bound, includes uncollected garbage; samples include both endpoints',
                       'post-GC retained Go heap includes fetched result strings and open statement/connection',
                       'RSS peak is Linux proc-status VmHWM through post-fetch capture, including startup; separate ru_maxrss has different accounting',
                       'fresh client cgroup peak/current include runtime, native memory and charged page cache',
                       'sampling/forced GC perturb this separate Go Arrow control; not native timing evidence']}


def audit(output, profiles):
    data = [validate(json.loads((Path(output)/suite/'summary.json').read_text()), profiles) for suite in QUERIES]
    for key in ('baseline_source_commit', 'changed_source_commit', 'memory_test_sha256'):
        require(data[0]['method'][key] == data[1]['method'][key], 'cross-suite memory source/test differs')
    return {'unique_conditions': 8, 'validated_executions': sum(len(d['records']) for d in data),
            'fresh_processes': 24, 'exact_primary_typed_results_matched': True,
            'method': {k: data[0]['method'][k] for k in ('baseline_source_commit', 'changed_source_commit', 'memory_test_sha256')}}


def report(output, profiles):
    """Render only complete, audited controls; retain each trial in linked JSON and tables."""
    checked = audit(output, profiles)
    metrics = ('sampled_heap_alloc_peak_bytes', 'heap_alloc_post_gc_bytes',
               'process_lifetime_peak_rss_bytes', 'client_cgroup_after_fetch_peak_bytes')
    heading = '| Suite / query / source | Sampled heap peak | Post-GC heap | Process RSS peak | Fresh cgroup peak |'
    lines = ['# Supplemental client memory controls', '',
             '24 fresh client processes; three trials per condition. All values below are MiB (bytes / 1,048,576). '
             'Every result matches the primary profile schema, row count and typed multiset digest.', '',
             'This separate Go Arrow control samples HeapAlloc every 10 ms plus both endpoints. Its sampled peak is a lower bound '
             'and includes uncollected garbage. Post-GC retained heap includes fetched result strings and open statement/connection. '
             'Process RSS peak is Linux proc-status VmHWM through post-fetch capture, including startup; the separately recorded '
             'ru_maxrss counter can differ. Fresh-container cgroup peak includes runtime/native allocations and charged page cache '
             'through post-fetch capture. Sampling and forced GC perturb execution. These are not native timing measurements '
             'and cannot establish a universal peak-memory reduction.', '',
             'Source commits: baseline `' + checked['method']['baseline_source_commit'] + '`, changed `' +
             checked['method']['changed_source_commit'] + '`. Memory test SHA-256: `' + checked['method']['memory_test_sha256'] + '`.', '',
             '## Medians of three trials', '', heading, '|---|---:|---:|---:|---:|']
    trials = ['## All memory trials', '', heading.replace('source |', 'source / trial |'), '|---|---:|---:|---:|---:|']
    allocations = ['## Primary CPU-profile cumulative allocation', '',
                   'TotalAlloc measures cumulative Go allocation during ExecuteQuery plus full fetch, rather than retained or peak memory. '
                   'These are the three separate instrumented primary profile trials, not the memory-control processes.', '',
                   '| Suite / query / source | Median MiB | Trial 0 / 1 / 2 MiB |', '|---|---:|---|']
    for suite in QUERIES:
        data = validate(json.loads((Path(output)/suite/'summary.json').read_text()), profiles)
        for q in QUERIES[suite]:
            for mode in PINS:
                name = f'{suite.upper()} Q{q} {mode}'
                rows = sorted((r for r in data['records'] if r['query_id'] == q and r['mode'] == mode), key=lambda r: r['repeat'])
                link = f'[{name}]({suite}/summary.json)'
                values = lambda r: ' | '.join(f'{r[k]/(1<<20):.3f}' for k in metrics)
                lines.append('| ' + link + ' | ' + values({k: median(r[k] for r in rows) for k in metrics}) + ' |')
                trials.extend('| ' + name + f' / {r["repeat"]} | ' + values(r) + ' |' for r in rows)
                primary_path = Path(profiles)/suite/f'q{q}-{mode}'/'summary.json'
                primary = json.loads(primary_path.read_text())
                alloc = [r['allocated_bytes'] for r in primary['query_metrics']]
                require(all(type(n) is int and n >= 0 for n in alloc), 'invalid primary TotalAlloc')
                target = Path(os.path.relpath(primary_path, output)).as_posix()
                allocations.append(f'| [{name}]({target}) | {median(alloc)/(1<<20):.3f} | ' +
                                   ' / '.join(f'{n/(1<<20):.3f}' for n in alloc) + ' |')
    return '\n'.join(lines + [''] + trials + [''] + allocations) + '\n'


def launch(host, label, baseline, changed, test_source):
    identity(baseline, 40); identity(changed, 40)
    require(baseline != changed and re.fullmatch('[a-z0-9-]{1,40}', label), 'invalid revisions/label')
    code = r'''
import base64,hashlib,json,os,pathlib,shlex,subprocess
root=pathlib.Path(ROOT);prefix=PREFIX;out=root/('memory-'+LABEL);cfg=json.loads((root/'config.json').read_text());suite=cfg['suite'];repo=root/'source'
for suffix in ['-prepare','-run','-profile']:
 if subprocess.run(['systemctl','is-active','--quiet',prefix+suffix]).returncode==0:raise RuntimeError('fixture busy')
rows=[json.loads(x) for x in (root/'results'/suite/'queries.jsonl').read_text().splitlines()]
assert len(rows)=={'tpch':22,'tpcds':99}[suite]
assert all(r[e+'_status']=='ok' and r[e+'_validated_executions']==4 for r in rows for e in ['redis','duckdb','postgresql','clickhouse'])
out.mkdir(mode=0o700);payload=base64.b64decode(TEST)
method={'suite':suite,'baseline_source_commit':BASELINE,'changed_source_commit':CHANGED,'memory_test_sha256':hashlib.sha256(payload).hexdigest(),'binary_sha256':{},'query_sha256':{},'fresh_client_process':True,'repeats':3,'heap_sample_interval_ms':10,'client_cpu_set':'4-7','client_memory_limit_bytes':8589934592,'allocator':'Go Arrow','profilers_ping_diagnostics':False,'telemetry_disabled':True,'query_workers':4,'query_worker_budget':4,'hash_batch_reads':False,'rss_measurement':'Linux proc-status VmRSS/VmHWM, same-snapshot pairs; ru_maxrss separate'}
worker=r"""
def run(*args,**kw):return subprocess.check_output(args,text=True,**kw).strip()
def proof():
 pid=run('docker','inspect','-f','{{.State.Pid}}',prefix+'-redis-software-1')
 subprocess.run(['nsenter','-t',pid,'-n',str(root/'venv/bin/python'),str(root/'ec2/export.py'),str(root)],check=True,stdout=subprocess.DEVNULL)
 return json.loads((root/'public-export'/suite/'redis-postflight.json').read_text())
result={'method':method,'preflight':proof(),'records':[]}
env={**os.environ,'PATH':str(root/'go/bin')+':'+os.environ['PATH'],'GOCACHE':str(root/'go-cache'),'GOMODCACHE':str(root/'go-mod-cache')}
connection=json.loads((root/'private/connection.json').read_text())
queries={'tpch':['1','9'],'tpcds':['4','76']}[suite]
for mode,revision in [('baseline',BASELINE),('changed',CHANGED)]:
 src=out/(mode+'-source');subprocess.run(['git','-C',str(repo),'worktree','add','--detach',str(src),revision],check=True)
 assert run('git','-C',str(src),'rev-parse','HEAD')==revision
 test=src/'go/olap_query_memory_test.go'
 if test.exists():assert test.read_bytes()==payload,'existing memory test differs from frozen payload'
 else:test.write_bytes(payload)
 binary=out/(mode+'.test');subprocess.run(['go','test','-c','-o',str(binary),'.'],cwd=src/'go',env=env,check=True)
 binary.chmod(0o755);method['binary_sha256'][mode]=hashlib.sha256(binary.read_bytes()).hexdigest();subprocess.run(['chown','-R','1000:1000',str(out)],check=True)
 for query in queries:
  sql=root/'results'/suite/'queries'/(query+'.sql');method['query_sha256'][query]=hashlib.sha256(sql.read_bytes()).hexdigest()
  for trial in range(3):
   args=['docker','run','--rm','--user','1000:1000','--network','container:'+prefix+'-redis-software-1','--cpuset-cpus','4-7','--memory','8g','--memory-swap','8g','-v',str(root)+':'+str(root)]
   options={'REDIS_URI':connection['uri'],'SSL_CERT_FILE':str(repo/'go/build/test-tls/ca.pem'),'REDIS_RETAINED_CONTROL_PERSISTENCE':'guaranteed','GOMAXPROCS':'4','REDIS_ADBC_TELEMETRY_DISABLED':'true','REDIS_OLAP_MEMORY_SQL_FILE':str(sql)}
   for k,v in options.items():args+=['-e',k+'='+v]
   args+=[prefix+'-client',str(binary),'-test.run=^TestOLAPQueryMemory$','-test.v','-test.count=1','-test.timeout=120s']
   text=run(*args);(out/(mode+'-'+query+'-'+str(trial)+'.private.log')).write_text(text)
   lines=[json.loads(x[x.index('{'):]) for x in text.splitlines() if '"memory_control":true' in x]
   assert len(lines)==1 and '\nPASS\n' in '\n'+text+'\n' and '--- FAIL:' not in text
   result['records'].append({'mode':mode,'query_id':query,'repeat':trial,**lines[0]})
result['postflight']=proof();(out/'summary.json').write_text(json.dumps(result,indent=2)+'\n')
"""
script=out/'run.py';script.write_text('import base64,hashlib,json,os,pathlib,subprocess\n'+
 'root=pathlib.Path('+repr(str(root))+');repo=root/"source";prefix='+repr(prefix)+';out=pathlib.Path('+repr(str(out))+');suite='+repr(suite)+'\n'+
 'payload=base64.b64decode('+repr(TEST)+');method='+repr(method)+'\n'+worker)
script.chmod(0o700)
subprocess.run(['systemctl','reset-failed',prefix+'-profile'],check=False,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
subprocess.run(['systemd-run','--unit',prefix+'-profile','--property','StandardOutput=append:'+str(out/'private.log'),'--property','StandardError=append:'+str(out/'private.log'),'/usr/bin/python3',str(script)],check=True,stdout=subprocess.DEVNULL)
print(json.dumps({'started':True,'suite':suite}))
'''
    values = {'ROOT': host['root'], 'PREFIX': host['prefix'], 'LABEL': label,
              'BASELINE': baseline, 'CHANGED': changed, 'TEST': base64.b64encode(test_source).decode()}
    for name, value in values.items():
        code = re.sub(r'\b' + name + r'\b', lambda _: repr(value), code)
    return "python3 - <<'PY'\n" + code + "\nPY"


def collect_script(host, label, wait=False):
    require(isinstance(label, str) and re.fullmatch('[a-z0-9-]{1,40}', label), 'invalid label')
    require(type(wait) is bool, 'invalid wait flag')
    source = f'''import pathlib,subprocess,time
root=pathlib.Path({host['root']!r});unit={host['prefix']+'-profile'!r};deadline=time.monotonic()+540
while subprocess.run(['systemctl','is-active','--quiet',unit]).returncode==0:
 if not {wait!r}:raise RuntimeError('memory control still active')
 if time.monotonic()>deadline:raise TimeoutError('memory control wait deadline')
 time.sleep(2)
if subprocess.check_output(['systemctl','show',unit,'-p','Result','--value'],text=True).strip()!='success':raise RuntimeError('memory control service failed')
print((root/{'memory-'+label!r}/'summary.json').read_text())
'''
    return "python3 - <<'PY'\n" + source + "\nPY"


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('action', choices=['launch', 'collect', 'audit'])
    p.add_argument('--private', type=Path); p.add_argument('--suite', choices=QUERIES)
    p.add_argument('--label'); p.add_argument('--baseline-revision'); p.add_argument('--changed-revision')
    p.add_argument('--output', type=Path); p.add_argument('--profiles', type=Path)
    p.add_argument('--wait', action='store_true', help='collect waits up to nine minutes for the owned service')
    a = p.parse_args()
    if a.action == 'audit':
        if not a.output or not a.profiles: p.error('audit requires --output and --profiles')
        data = audit(a.output, a.profiles)
        rendered = report(a.output, a.profiles)
        (a.output/'audit.json').write_text(json.dumps(data, indent=2, allow_nan=False)+'\n')
        (a.output/'RESULTS.md').write_text(rendered)
        print('Audited supplemental memory executions:', data['validated_executions']); return
    if not a.private or not a.suite or not a.label: p.error('launch/collect require --private, --suite and --label')
    private = a.private.resolve()
    if private.is_relative_to(REPO) or not re.fullmatch('[a-z0-9-]{1,40}', a.label): p.error('invalid private path/label')
    state = json.loads((private/'state.json').read_text()); ec2, ssm = clients(state['config']['region']); verify_owned(ec2, state)
    host = next(h for h in state['hosts'] if h['suite'] == a.suite)
    if a.action == 'launch':
        source = (REPO/'go/olap_query_memory_test.go').read_bytes()
        text = command(ssm, host, launch(host, a.label, a.baseline_revision, a.changed_revision, source), private)
        print(text)
    else:
        if not a.output or not a.profiles: p.error('collect requires --output and --profiles')
        data = validate(json.loads(command(ssm, host, collect_script(host, a.label, a.wait), private)), a.profiles)
        dest = a.output/a.suite; dest.mkdir(parents=True, exist_ok=False)
        (dest/'summary.json').write_text(json.dumps(data, indent=2, allow_nan=False)+'\n')
        print('Collected validated supplemental memory controls:', a.suite)


if __name__ == '__main__':
    main()
