"""Validate sanitized journals and summarize final same-host comparisons."""
import argparse
from collections import defaultdict
import json
from pathlib import Path
import random
import statistics


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('directory', type=Path)
    args = ap.parse_args()
    root = args.directory
    journals = {}
    for phase, counts in [('initial', {'baseline': 56, 'candidate': 112}),
                          ('final', {'baseline': 72, 'candidate': 144})]:
        for host, expected in counts.items():
            value = json.loads((root / f'{phase}-{host}.json').read_text())
            assert value['complete'] and len(value['trials']) == expected
            for boundary in ('preflight', 'postflight'):
                cfg = value[boundary]
                assert cfg['query_performance_factor'] == {'active': True, 'scaling_factor': 4}
                assert cfg['data_persistence'] == 'aof' and cfg['aof_policy'] == 'appendfsync-always'
            for trial in value['trials']:
                assert trial['validated'] and trial['seconds'] > 0 and trial['profile'] == 'fastest'
                assert trial['warmup'] == (trial['repeat'] == -1)
                metrics = trial.get('metrics', {})
                commands = trial.get('commands', {})
                candidate = trial['arm'] == 'candidate'
                if trial['shape'] == 'typed':
                    command = 'arrow.hinsert.typed.if' if candidate else 'arrow.hinsert.if'
                    assert commands[command] == 79
                if trial['shape'] == 'topk':
                    assert bool(metrics.get('segment_topk_pages', 0)) == candidate
                    if candidate:
                        assert metrics['segment_topk_input_rows'] == trial['rows']
                if trial['shape'] == 'wide' and phase == 'final':
                    assert bool(metrics.get('wide_hash_requests', 0)) == (candidate and trial['columns'] >= 64)
            journals[phase, host] = value

    def groups(phase, host):
        out = defaultdict(dict)
        for t in journals[phase, host]['trials']:
            if not t['warmup']:
                key = t['shape'], t['rows'], t['columns'], t['arm']
                assert t['repeat'] not in out[key]
                out[key][t['repeat']] = t['seconds']
        for samples in out.values():
            assert sorted(samples) == list(range(7))
        return out

    summary = {'timed_trials': 384, 'measured_trials': 336, 'discarded_trial_warmups': 48,
               'final_same_host': [], 'initial_same_host': []}
    for phase in ('initial', 'final'):
        g = groups(phase, 'candidate')
        independent = groups(phase, 'baseline')
        for shape, rows, columns, arm in sorted(g):
            if arm != 'candidate':
                continue
            before = g[shape, rows, columns, 'baseline']
            after = g[shape, rows, columns, 'candidate']
            b, a = statistics.median(before.values()), statistics.median(after.values())
            ratios = [before[i] / after[i] for i in range(7)]
            rng = random.Random(31042)
            boot = sorted(statistics.median(rng.choices(ratios, k=7)) for _ in range(10000))
            original = statistics.median(independent[shape, rows, columns, 'baseline'].values())
            summary[phase + '_same_host'].append({
                'shape': shape, 'rows': rows, 'columns': columns, 'samples_per_arm': 7,
                'current_seconds': b, 'candidate_seconds': a, 'speedup': b/a,
                'elapsed_reduction_percent': 100*(1-a/b),
                'paired_speedup_range': [min(ratios), max(ratios)],
                'paired_median_bootstrap95': [boot[249], boot[9749]],
                'old_module_host_current_seconds': original,
                'new_module_legacy_api_elapsed_change_percent': 100*(b/original-1),
            })
    (root / 'summary.json').write_text(json.dumps(summary, indent=2) + '\n')
    for row in summary['final_same_host']:
        print(row['shape'], row['rows'], row['columns'],
              f"{row['current_seconds']:.6f} -> {row['candidate_seconds']:.6f}s, {row['speedup']:.3f}x")


if __name__ == '__main__':
    main()
