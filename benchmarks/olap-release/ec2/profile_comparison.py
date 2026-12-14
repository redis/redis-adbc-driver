"""Compare the four same-binary #871 transport controls from public profiles."""
import argparse
import json
from pathlib import Path
from statistics import median

PAIRS = [('tpch', '1', 'q1-legacy', 'q1-batch'), ('tpch', '9', 'q9-legacy', 'q9-batch'),
         ('tpcds', '4', 'q4-legacy', 'q4-batch'), ('tpcds', '76', 'q76-legacy', 'q76-batch')]


def compare(root):
    output = []
    for suite, query, legacy, batch in PAIRS:
        data = [json.loads((root/suite/label/'summary.json').read_text()) for label in (legacy,batch)]
        a,b = data
        for key in ['driver_source_commit','profile_test_sha256','query_sha256','query_workers','client_cpu_set',
                    'client_memory_limit_bytes','memory_profile_rate','profile_repeats','ping_probe_interval_ms']:
            if a['method'][key]!=b['method'][key]:raise ValueError(f'{suite} {query}: method {key} changed')
        assert a['method']['query_id']==b['method']['query_id']==query
        assert a['profile_binary_sha256']==b['profile_binary_sha256']
        assert a['method']['hash_batch_reads']=='false' and b['method']['hash_batch_reads']=='true'
        records = [r for d in data for r in d['query_metrics']]
        assert all(len(d['query_metrics'])==3 for d in data)
        assert len({r['typed_multiset_sha256'] for r in records})==1 and len({r['rows'] for r in records})==1
        modes = {}
        for mode,d in zip(['legacy','batch'],data):
            rows = d['query_metrics']
            metrics = ['elapsed_seconds','allocated_bytes','allocations','gcs','gc_pause_ns','redis_commands',
                       'redis_hmget_commands','redis_fcall_ro_commands','redis_pipeline_executions',
                       'connection_read_bytes','connection_written_bytes','redis_round_trip_worker_seconds',
                       'ping_p50_seconds','ping_p95_seconds','ping_p99_seconds','ping_max_seconds']
            modes[mode] = {key:median(r[key] for r in rows) for key in metrics}
            modes[mode].update(client_cpu_seconds=median(r['client_user_cpu_seconds']+r['client_system_cpu_seconds'] for r in rows),
                               server_cpu_seconds_all_three=d['server_cgroup']['cpu_usage_seconds_delta'],
                               ping_samples=sum(r['ping_samples'] for r in rows),ping_errors=sum(r['ping_errors'] for r in rows))
        output.append({'suite':suite,'query':query,'typed_multiset_sha256':records[0]['typed_multiset_sha256'],
                       'rows':records[0]['rows'],'source_commit':a['method']['driver_source_commit'],
                       'same_binary_sha256':a['profile_binary_sha256'],**modes})
    lines=['# Isolated HASH transport controls','',
           'Same compiled driver/test binary per query; explicit option false then true. Three instrumented executions each.',
           'All six typed result multisets match per query. These are attribution profiles, not primary native benchmark timings.','',
           '| Query | Go elapsed s/query, legacy/batch | Client commands, legacy/batch | Pipeline dispatches, legacy/batch | Server CPU s/3 runs, legacy/batch | Go allocated GB, legacy/batch | PING p99 ms, legacy/batch |',
           '|---|---:|---:|---:|---:|---:|---:|']
    for row in output:
        a,b=row['legacy'],row['batch']
        label={'tpch':'TPC-H','tpcds':'TPC-DS'}[row['suite']]
        pair=lambda k,scale=1: f"{a[k]*scale:.3f} / {b[k]*scale:.3f}"
        lines.append(f"| {label} Q{row['query']} | {pair('elapsed_seconds')} | {a['redis_commands']:,} / {b['redis_commands']:,} | {a['redis_pipeline_executions']:,} / {b['redis_pipeline_executions']:,} | {pair('server_cpu_seconds_all_three')} | {pair('allocated_bytes',1e-9)} | {pair('ping_p99_seconds',1000)} |")
    lines+=['','Elapsed time, allocations and p99 are medians across the three per-run values. Server CPU brackets the whole three-run process,',
            'including connection/test setup, profiling and a separate PING connection. PING p99 includes network and client scheduling;',
            'the sample counts and every per-run percentile remain in the JSON. Pipeline dispatch counts are not packet RTTs.',
            'The 10 ms probe drops missed ticks rather than queuing them. These are not controlled-load tail-latency SLO measurements.',
            'CPU/4096-byte allocation sampling and diagnostics perturb these profiles. Native C Arrow timings remain in the suite reports.',
            'No claim of statistical significance or universal improvement follows from this ordered pair.']
    return '\n'.join(lines)+'\n',output


def main():
    p=argparse.ArgumentParser(description=__doc__);p.add_argument('root',type=Path);args=p.parse_args()
    markdown,data=compare(args.root)
    (args.root/'COMPARISON.md').write_text(markdown)
    (args.root/'comparison.json').write_text(json.dumps(data,indent=2)+'\n')


if __name__=='__main__':main()
