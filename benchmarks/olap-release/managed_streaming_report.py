"""Run and audit actual-TCP streaming controls using a prebuilt Go test binary.

The caller builds each binary from a verified source/dependency checkout. This
runner records the supplied pins, binary/test hashes, every trial and scopes.
No Redis, Docker, AWS or external network service is used by the controls.
"""
import argparse
import hashlib
import json
import math
import os
from pathlib import Path
import re
from statistics import median
import subprocess

REPO = Path(__file__).resolve().parents[2]
CASES = {
    'narrow-page': (10000, 3, 1, 1360051),
    'wide-values-page': (10000, 3, 1, 4630051),
    'wide-columns-page': (10000, 16, 1, 5980051),
    'oversized-frame': (10000, 16, 1, 23420051),
    'oversized-bulk': (1, 1, 1, 20971619),
    'four-cursor-pages': (10000, 16, 4, 5980051),
}
MODES = ('raw', 'stream-retain16MiB')
TEST_FILES = ('managed_raw_transport_bench_test.go', 'managed_raw_streaming_bench_test.go',
              'managed_raw_streaming_memory_test.go')
SCOPE = 'both synthetic TCP peer and driver client, including full row/key/value validation; not Redis or native Arrow query timing'
BYTE_FIELDS = ('allocated_bytes', 'allocated_objects', 'heap_alloc_before_bytes',
               'heap_alloc_after_fetch_bytes', 'heap_alloc_post_gc_bytes', 'sampled_heap_alloc_peak_bytes',
               'heap_samples', 'peak_buffer_capacity_bytes', 'retained_buffer_capacity_bytes',
               'process_lifetime_rusage_peak_rss_bytes')
SCOPES = [
    'Actual loopback TCP peer and driver client share one process; full row/key/value validation is included.',
    'Timed benchmarks and instrumented memory controls are separate. These are not Redis or native Arrow query timings.',
    'Memory trials use fresh processes with a warm-up, 1 ms heap sampling plus endpoints, and post-fetch forced GC.',
    'Sampled heap peak is a lower bound including garbage and both endpoints; retained heap includes peer frame, first/last rows, connection and permitted buffer.',
    'CPU covers both endpoints and validation; lifetime ru_maxrss includes construction and warm-up, not just the measured interval.',
    'Reusable cursor-buffer capacity is separate from total frame memory: RawCmd has no reusable cursor buffer (zero here), but its temporary owned frame still allocates and contributes to heap/RSS.',
    'All regressions and every trial remain in summary.json; no universal latency or peak-memory improvement is implied.',
]


def require(ok, message):
    if not ok:
        raise ValueError(message)


def number(value, positive=False):
    require(type(value) in (int, float) and math.isfinite(value) and value >= 0, 'invalid metric')
    require(not positive or value > 0, 'nonpositive metric')
    return value


def integer(value, positive=False):
    number(value, positive)
    require(type(value) is int, 'noninteger metric')
    return value


def condition(case, mode):
    require(case in CASES and mode in MODES, 'unknown TCP condition')
    return CASES[case]


def capacity(case, mode, peak, retained):
    integer(peak); integer(retained)
    require(retained <= 16 << 20 and retained <= peak, 'invalid retained capacity')
    if mode == 'raw':
        require(peak == retained == 0, 'raw mode has reusable buffer')
    else:
        require(peak >= CASES[case][3], 'incomplete frame capacity')
        if case.startswith('oversized-'):
            require(retained == 0, 'oversized frame retained')
        else:
            require(retained > 0, 'ordinary frame not retained')


def memory_record(data):
    case, mode = data['case'], data['mode']; rows, columns, pages, size = condition(case, mode)
    require(data['process_scope'] == SCOPE and data['complete_binary_rows_validated'] is True, 'wrong validation/scope')
    require(data['goos'] in ('linux', 'darwin') and data['goarch'] in ('amd64', 'arm64'), 'unsupported platform')
    require(re.fullmatch(r'go[0-9]+\.[0-9]+(?:\.[0-9]+)?', data['go_version']), 'invalid Go version')
    require(all(type(data[k]) is int and data[k] == v for k, v in
                {'rows_per_page': rows, 'columns': columns, 'pages': pages,
                 'frame_bytes': size, 'heap_sample_interval_ms': 1}.items()), 'fixture/sampling differs')
    output = {k: data[k] for k in ('case', 'mode', 'goos', 'goarch', 'go_version', 'process_scope',
                                  'complete_binary_rows_validated', 'rows_per_page', 'columns', 'pages',
                                  'frame_bytes', 'heap_sample_interval_ms')}
    for key in BYTE_FIELDS:
        output[key] = integer(data[key], key not in ('peak_buffer_capacity_bytes', 'retained_buffer_capacity_bytes'))
    for key in ('elapsed_seconds_instrumented', 'process_cpu_user_seconds', 'process_cpu_system_seconds'):
        output[key] = number(data[key], key == 'elapsed_seconds_instrumented')
    require(output['heap_samples'] >= 2 and output['sampled_heap_alloc_peak_bytes'] >=
            max(output['heap_alloc_before_bytes'], output['heap_alloc_after_fetch_bytes']), 'invalid sampled peak')
    capacity(case, mode, output['peak_buffer_capacity_bytes'], output['retained_buffer_capacity_bytes'])
    return output


def parse_memory(text):
    require(re.search(r'^PASS$', text, re.M) and not re.search(r'^FAIL', text, re.M), 'memory process did not pass')
    candidates = []
    for line in text.splitlines():
        if ': {' in line:
            data = json.loads(line.split(': ', 1)[1])
            if 'complete_binary_rows_validated' in data:
                candidates.append(data)
    require(len(candidates) == 1, 'expected one complete memory record')
    return memory_record(candidates[0])


def benchmark_record(data):
    case, mode = data['case'], data['mode']; _, _, pages, size = condition(case, mode)
    output = {'case': case, 'mode': mode, 'iterations': integer(data['iterations'], True)}
    for key in ('ns/op', 'B/op', 'allocs/op', 'frame-B', 'pages/op', 'peak-buffer-cap-B', 'retained-buffer-cap-B'):
        value = number(data[key], key not in ('peak-buffer-cap-B', 'retained-buffer-cap-B'))
        if key != 'ns/op':
            require(value == int(value), 'noninteger benchmark count')
            value = int(value)
        output[key] = value
    require(output['frame-B'] == size and output['pages/op'] == pages, 'benchmark fixture differs')
    capacity(case, mode, output['peak-buffer-cap-B'], output['retained-buffer-cap-B'])
    return output


def parse_benchmarks(text):
    require(re.search(r'^PASS$', text, re.M) and not re.search(r'^FAIL', text, re.M), 'benchmark process did not pass')
    records = []
    pattern = re.compile(r'^BenchmarkManagedStreamingPages/([^/]+)/(raw|stream-retain16MiB)-[0-9]+\s+([0-9]+)\s+(.+)$')
    for line in text.splitlines():
        match = pattern.match(line)
        if match:
            case, mode, iterations, tail = match.groups(); fields = tail.split()
            require(len(fields) % 2 == 0, 'incomplete benchmark metrics')
            values = {'case': case, 'mode': mode, 'iterations': int(iterations)}
            for value, unit in zip(fields[::2], fields[1::2]):
                require(unit not in values, 'duplicate benchmark unit')
                values[unit] = number(float(value))
            records.append(benchmark_record(values))
    return records


def module_manifest(data):
    require(data['Path'] == 'github.com/redis/go-redis/v9', 'wrong canonical module path')
    version = r'v9\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.+-]+)?'
    require(re.fullmatch(version, data['Version']), 'invalid canonical module version')
    output = {k: data[k] for k in ('Path', 'Version')}
    if data.get('Sum'):
        require(re.fullmatch(r'h1:[A-Za-z0-9+/]{43}=', data['Sum']), 'invalid module sum')
        output['Sum'] = data['Sum']
    if data.get('Replace'):
        replacement = data['Replace']
        require(re.fullmatch(r'github.com/[A-Za-z0-9_.-]+/go-redis/v9', replacement['Path']), 'nonpublic module replacement')
        require(re.fullmatch(version, replacement['Version']), 'invalid replacement version')
        require(re.fullmatch(r'h1:[A-Za-z0-9+/]{43}=', replacement['Sum']), 'invalid replacement sum')
        output['Replace'] = {k: replacement[k] for k in ('Path', 'Version', 'Sum')}
    else:
        require('Sum' in output, 'missing active module sum')
    return output


def validate_summary(data):
    method = data['method']; repeats = integer(method['repeats'], True); require(repeats <= 10, 'too many repeats')
    require(re.fullmatch('[0-9a-f]{40}', method['driver_source_commit']), 'invalid driver pin')
    require(re.fullmatch(r'v9\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.+-]+)?', method['goredis_module_version']), 'invalid dependency pin')
    require(re.fullmatch('[a-z0-9-]{1,80}', method['label']), 'invalid method label')
    require(re.fullmatch('[0-9a-f]{64}', method['binary_sha256']), 'invalid binary hash')
    require(set(method['test_source_sha256']) == set(TEST_FILES) and all(re.fullmatch('[0-9a-f]{64}', v)
            for v in method['test_source_sha256'].values()), 'invalid test source hashes')
    require(method['fresh_memory_processes'] is True, 'memory process reuse')
    require(re.fullmatch('[1-9][0-9]*(?:ms|s|x)', method['benchmark_duration']), 'invalid benchmark duration')
    module = module_manifest(method['module'])
    require(module['Version'] == method['goredis_module_version'], 'dependency version differs from actual module manifest')
    result = {'method': {k: method[k] for k in ('repeats', 'driver_source_commit', 'goredis_module_version',
              'label', 'binary_sha256', 'test_source_sha256', 'fresh_memory_processes', 'benchmark_duration')}, 'limits': SCOPES}
    result['method']['module'] = module
    for kind, validator in (('benchmarks', benchmark_record), ('memory', memory_record)):
        seen = set(); rows = []
        for raw in data[kind]:
            row = validator(raw); n = integer(raw['repeat']); key = row['case'], row['mode'], n
            require(n < repeats and key not in seen, 'duplicate/unexpected repetition'); seen.add(key)
            rows.append({**row, 'repeat': n})
        require(seen == {(c, m, n) for c in CASES for m in MODES for n in range(repeats)}, 'incomplete conditions')
        result[kind] = rows
    platforms = {(r['goos'], r['goarch'], r['go_version']) for r in result['memory']}
    require(len(platforms) == 1, 'memory platforms differ')
    return result


def report(data):
    data = validate_summary(data); m = data['method']
    lines = ['# Actual-TCP managed streaming controls', '', f"Method `{m['label']}`; driver `{m['driver_source_commit']}`; "
             f"go-redis module `{m['goredis_module_version']}`; {m['repeats']} repetitions per condition; timed benchmark duration `{m['benchmark_duration']}`.", '', *SCOPES, '',
             'Module identity: `' + m['module']['Path'] + '@' + m['module']['Version'] + '`. ' +
             ('Temporary experimental replacement: `' + m['module']['Replace']['Path'] + '@' + m['module']['Replace']['Version'] + '`. This is not a merged official client release.' if 'Replace' in m['module'] else 'No module replacement.'), '',
             '## Timed complete fetch and validation', '',
             '| Case / mode | Median ms/op | Allocated B/op | Objects/op | Reusable cursor buffer peak / retained MiB |',
             '|---|---:|---:|---:|---:|']
    for case in CASES:
        for mode in MODES:
            rows = [r for r in data['benchmarks'] if r['case'] == case and r['mode'] == mode]
            med = lambda k: median(r[k] for r in rows)
            lines.append(f'| {case} / {mode} | {med("ns/op")/1e6:.3f} | {med("B/op"):.0f} | {med("allocs/op"):.0f} | '
                         f'{med("peak-buffer-cap-B")/(1<<20):.3f} / {med("retained-buffer-cap-B")/(1<<20):.3f} |')
    lines += ['', '## Separate fresh-process memory controls', '',
              'All sizes below are MiB; CPU values are seconds for both endpoints and validation. Every trial is in [summary.json](summary.json).', '',
              '| Case / mode | CPU user / system | Sampled heap peak | Post-GC heap | Lifetime RSS peak |',
              '|---|---:|---:|---:|---:|']
    for case in CASES:
        for mode in MODES:
            rows = [r for r in data['memory'] if r['case'] == case and r['mode'] == mode]
            med = lambda k: median(r[k] for r in rows)
            lines.append(f'| {case} / {mode} | {med("process_cpu_user_seconds"):.6f} / {med("process_cpu_system_seconds"):.6f} | '
                         f'{med("sampled_heap_alloc_peak_bytes")/(1<<20):.3f} | {med("heap_alloc_post_gc_bytes")/(1<<20):.3f} | '
                         f'{med("process_lifetime_rusage_peak_rss_bytes")/(1<<20):.3f} |')
    return '\n'.join(lines)+'\n'


def run(args):
    require(not args.output.exists(), 'output already exists')
    private = args.private_logs.resolve(); require(not private.is_relative_to(REPO), 'raw logs must stay outside repository')
    private.mkdir(mode=0o700, parents=True, exist_ok=True)
    method = {'repeats': args.repeats, 'driver_source_commit': args.source_sha,
              'goredis_module_version': args.goredis_version, 'label': args.method_label,
              'binary_sha256': hashlib.sha256(args.binary.read_bytes()).hexdigest(),
              'test_source_sha256': {name: hashlib.sha256((args.test_source_root/name).read_bytes()).hexdigest() for name in TEST_FILES},
              'fresh_memory_processes': True, 'benchmark_duration': args.benchtime,
              'module': module_manifest(json.loads(args.module_manifest.read_text()))}
    # Reject invalid provenance before launching any child processes.
    trial = {'method': method, 'benchmarks': [], 'memory': []}
    try:
        validate_summary(trial)
    except ValueError as error:
        if str(error) != 'incomplete conditions': raise
    env = {k: v for k, v in os.environ.items() if not k.startswith('REDIS_')}

    def execute(command, name, extra=None):
        path = private/name
        with path.open('x') as stream:
            path.chmod(0o600)
            result = subprocess.run(command, env={**env, **(extra or {})}, stdout=stream, stderr=subprocess.STDOUT, timeout=300)
        require(result.returncode == 0, 'control binary failed; inspect private logs')
        return path.read_text()

    timed = execute([str(args.binary.resolve()), '-test.run=^$', '-test.bench=^BenchmarkManagedStreamingPages/',
                     '-test.benchmem', '-test.benchtime='+args.benchtime, '-test.count='+str(args.repeats)], 'benchmarks.private.log')
    seen = {}
    for row in parse_benchmarks(timed):
        key = row['case'], row['mode']; n = seen.get(key, 0); seen[key] = n+1
        trial['benchmarks'].append({**row, 'repeat': n})
    for case in CASES:
        for mode in MODES:
            for n in range(args.repeats):
                text = execute([str(args.binary.resolve()), '-test.run=^TestManagedStreamingMemory$', '-test.v', '-test.count=1'],
                               f'{case}-{mode}-{n}.private.log',
                               {'REDIS_MANAGED_STREAMING_MEMORY_CASE': case, 'REDIS_MANAGED_STREAMING_MEMORY_MODE': mode})
                row = parse_memory(text); require((row['case'], row['mode']) == (case, mode), 'wrong memory condition')
                trial['memory'].append({**row, 'repeat': n})
    checked = validate_summary(trial); rendered = report(checked)
    args.output.mkdir(parents=True)
    (args.output/'summary.json').write_text(json.dumps(checked, indent=2, allow_nan=False)+'\n')
    (args.output/'RESULTS.md').write_text(rendered)
    print('Validated actual-TCP conditions:', len(checked['benchmarks']), 'timed and', len(checked['memory']), 'fresh memory trials')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--binary', type=Path); parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--private-logs', type=Path); parser.add_argument('--test-source-root', type=Path)
    parser.add_argument('--module-manifest', type=Path)
    parser.add_argument('--source-sha'); parser.add_argument('--goredis-version'); parser.add_argument('--method-label')
    parser.add_argument('--repeats', type=int, default=3); parser.add_argument('--benchtime', default='300ms')
    parser.add_argument('--audit', action='store_true')
    args = parser.parse_args()
    if args.audit:
        checked = validate_summary(json.loads((args.output/'summary.json').read_text()))
        require((args.output/'RESULTS.md').read_text() == report(checked), 'saved report differs')
        print('Audited actual-TCP conditions:', len(checked['benchmarks']), 'timed and', len(checked['memory']), 'fresh memory trials')
    else:
        if not all((args.binary, args.private_logs, args.test_source_root, args.source_sha, args.goredis_version, args.method_label, args.module_manifest)):
            parser.error('run requires binary, private-logs, test-source-root, source-sha, goredis-version, method-label and module-manifest')
        require(re.fullmatch('[1-9][0-9]*(?:ms|s|x)', args.benchtime), 'invalid benchmark duration')
        run(args)


if __name__ == '__main__':
    main()
