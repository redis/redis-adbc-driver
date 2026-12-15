"""Audit the merged-head journals and summarize both-host matched controls."""
import argparse
from collections import defaultdict
import hashlib
import json
from pathlib import Path
import random
import statistics


def grouped(journal):
    out = defaultdict(dict)
    for row in journal['trials']:
        if not row['warmup']:
            key = row['shape'], row['rows'], row['columns'], row['arm']
            assert row['repeat'] not in out[key]
            out[key][row['repeat']] = row['seconds']
    for samples in out.values():
        assert sorted(samples) == list(range(7))
    return out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('directory', type=Path)
    root = ap.parse_args().directory
    journals = {key: json.loads((root / name).read_text()) for key, name in {
        'original': 'original-stack-a.json', 'A': 'merged-stack-a.json',
        'B': 'merged-stack-b.json'}.items()}
    versions = {'original': 10, 'A': 11, 'B': 11}
    expected = {'original': 72, 'A': 144, 'B': 144}
    cells = {('wide', 2048, c) for c in (3, 13, 32, 64, 105)}
    cells |= {('topk', n, 1) for n in (8192, 100000)}
    cells |= {('typed', 10000, c) for c in (3, 105)}
    for key, journal in journals.items():
        assert journal['complete'] and len(journal['trials']) == expected[key]
        assert journal['module_version'] == versions[key]
        assert journal['module_library_sha256'] == journal['loaded_library_sha256']
        for boundary in ('preflight', 'postflight'):
            cfg = journal[boundary]
            assert cfg['query_performance_factor'] == {'active': True, 'scaling_factor': 4}
            assert cfg['aof_policy'] == 'appendfsync-always' and cfg['data_persistence'] == 'aof'
            assert cfg['memory_size'] == 4 * 1024**3 and cfg['search_workers'] == 6
            assert cfg['tls_mode'] == 'enabled' and not cfg['replication'] and cfg['shards_count'] == 1
            assert cfg['sched_policy'] == 'mnp' and cfg['conns'] == 32
            assert cfg['eviction_policy'] == 'noeviction' and not cfg['flex']
        for boundary in ('native_aof_preflight', 'native_aof_postflight'):
            assert journal[boundary] == {'appendonly': 'yes', 'appendfsync': 'always'}
        for row in journal['trials']:
            assert row['validated'] and row['seconds'] > 0 and row['profile'] == 'fastest'
            assert row['warmup'] == (row['repeat'] == -1)
            metrics, commands = row.get('metrics', {}), row.get('commands', {})
            if row['shape'] == 'typed':
                command = 'arrow.hinsert.typed.if' if row['arm'] == 'merged' else 'arrow.hinsert.if'
                assert commands[command] == 79
                assert row['indexes'] == 'all public fields, created before timing'
            if row['shape'] == 'topk':
                assert bool(metrics.get('segment_topk_pages')) == (row['arm'] == 'merged')
                if row['arm'] == 'merged':
                    assert metrics['segment_topk_input_rows'] == row['rows']
        arms = ('baseline',) if key == 'original' else ('baseline', 'merged')
        assert set(grouped(journal)) == {(*cell, arm) for cell in cells for arm in arms}
    assert journals['A']['source_pins'] == journals['B']['source_pins'] == journals['original']['source_pins']
    assert journals['A']['controller_sha256'] == journals['B']['controller_sha256'] == journals['original']['controller_sha256']
    assert hashlib.sha256((root / 'controller.py').read_bytes()).hexdigest() == journals['A']['controller_sha256']
    build = json.loads((root / 'build-proof.json').read_text())
    assert build[0]['module_source_sha256'] == build[1]['module_source_sha256']
    assert build[0]['workload_sha256'] == build[1]['workload_sha256']
    assert build[0]['pins']['driver'] == journals['A']['source_pins']['driver']
    assert build[0]['pins']['module'] == journals['A']['source_pins']['module']
    for proof in build:
        assert proof['driver_tree_clean']
        assert proof['baseline_patch_sha256'] == hashlib.sha256((root.parent / '2026-12-14' / 'baseline-driver.patch').read_bytes()).hexdigest()
    verification = json.loads((root / 'verification.json').read_text())
    for proof in verification:
        assert proof['complete'] and proof['verified_4x_qpf'] and len(proof['software_tests']) == 20
        assert proof['binary_sha256'] == journals[proof['host']]['binaries_sha256']['merged']
    for name, digest in build[0]['workload_sha256'].items():
        assert hashlib.sha256((root / 'sources' / name).read_bytes()).hexdigest() == digest
    original = grouped(journals['original'])
    groups = {host: grouped(journals[host]) for host in ('A', 'B')}
    result = {'source_pins': journals['A']['source_pins'], 'timed_trials': 360,
              'measured_trials': 315, 'discarded_trial_warmups': 45, 'cells': []}
    for shape, rows, columns, arm in sorted(groups['A']):
        if arm != 'merged':
            continue
        ref = statistics.median(original[shape, rows, columns, 'baseline'].values())
        cell = {'shape': shape, 'rows': rows, 'columns': columns,
                'original_stack_a_seconds': ref, 'hosts': {}}
        for host in ('A', 'B'):
            current = groups[host][shape, rows, columns, 'merged']
            baseline = groups[host][shape, rows, columns, 'baseline']
            value = statistics.median(current.values())
            control = statistics.median(baseline.values())
            ratios = [baseline[i] / current[i] for i in range(7)]
            rng = random.Random(16422)
            boots = sorted(statistics.median(rng.choices(ratios, k=7)) for _ in range(10000))
            cell['hosts'][host] = {
                'merged_seconds': value, 'same_module_original_driver_seconds': control,
                'driver_speedup': control/value, 'paired_driver_speedup_range': [min(ratios), max(ratios)],
                'paired_median_bootstrap95': [boots[249], boots[9749]],
                'samples': 7, 'merged_min_seconds': min(current.values()), 'merged_max_seconds': max(current.values())}
        cell['same_host_full_stack_speedup_a'] = ref / cell['hosts']['A']['merged_seconds']
        cell['merged_b_vs_a_elapsed_change_percent'] = 100*(cell['hosts']['B']['merged_seconds']/cell['hosts']['A']['merged_seconds']-1)
        result['cells'].append(cell)
    (root / 'summary.json').write_text(json.dumps(result, indent=2)+'\n')
    for cell in result['cells']:
        a, b = cell['hosts']['A'], cell['hosts']['B']
        print(cell['shape'], cell['rows'], cell['columns'],
              f"original={cell['original_stack_a_seconds']:.6f}s merged A={a['merged_seconds']:.6f}s B={b['merged_seconds']:.6f}s stack={cell['same_host_full_stack_speedup_a']:.3f}x")


if __name__ == '__main__':
    main()
