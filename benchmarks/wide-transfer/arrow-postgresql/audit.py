"""Reject incomplete or inconsistent wide-export evidence before publication."""
import argparse
import hashlib
import json
import math
from pathlib import Path
import statistics

ENGINES = ('redis_arrow', 'postgresql')


def audit(data):
    assert data['status'] == 'complete'
    assert data['fixture']['rows'] == 100000 and data['fixture']['columns'] == 105
    assert data['warmups_per_engine'] == 1 and data['measured_trials_per_engine'] == 6
    assert len(data['trials']) == 14
    for gate in ['preflight', 'postflight']:
        g = data[gate]
        assert g['distribution'] == 'Redis Software' and g['mode'] == 'RAM'
        assert g['qpf_active'] and g['qpf_scaling_factor'] == 4
        assert g['search_workers'] == 6 and g['routing'] == 'mnp' and g['connections'] == 32
        assert g['resp'] == 3 and g['tls'] and 'arrow' in g['modules']
    medians = {}
    for engine in ENGINES:
        trials = [t for t in data['trials'] if t['engine'] == engine]
        assert sorted(t['repeat'] for t in trials) == list(range(-1, 6))
        for t in trials:
            assert t['warmup'] == (t['repeat'] < 0)
            assert t['validated'] is True and t['rows'] == 100000
            assert math.isfinite(t['seconds']) and t['seconds'] > 0
            assert 0 < t['first_batch_seconds'] <= t['seconds']
            assert 0 < t['execute_fetch_ipc_seconds'] <= t['seconds']
            assert t['ipc_file_bytes'] > 0 and t['output_batches'] >= 25
            if engine == 'redis_arrow':
                m = t['arrow_metrics']
                assert m['rows'] == 100000 and m['ipc_bytes'] > 0 and m['wire_batches'] > 0
                assert m['hmget_pages'] + m['hgetall_pages'] > 0
        measured = [t['seconds'] for t in trials if not t['warmup']]
        median = statistics.median(measured)
        assert median == data['medians_seconds'][engine]
        medians[engine] = {'median_seconds': median, 'min_seconds': min(measured), 'max_seconds': max(measured)}
    return medians


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('results', nargs=2, type=Path)
    args = parser.parse_args()
    inputs = [json.loads(p.read_text()) for p in args.results]
    for key in ['driver_revision', 'module_revision', 'harness_sha256', 'generator_sha256', 'packages']:
        assert inputs[0][key] == inputs[1][key], key
    assert inputs[0]['fixture'] == inputs[1]['fixture']
    gates = [{**d['preflight'], 'modules': sorted(d['preflight']['modules'])} for d in inputs]
    assert gates[0] == gates[1]
    result = {f'host_{i + 1}': audit(d) for i, d in enumerate(inputs)}
    print(json.dumps({'status': 'passed', 'validated_full_exports': 28, 'measured_exports': 24,
                      'file_sha256': [hashlib.sha256(p.read_bytes()).hexdigest() for p in args.results],
                      'hosts': result}, indent=2))


if __name__ == '__main__':
    main()
