"""Audit and summarize the latest merged-source matched COPY/Redis insert journals."""
import argparse
from collections import defaultdict
import hashlib
import json
import math
from pathlib import Path
import statistics


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('directory', type=Path)
    root = parser.parse_args().directory
    journals = {engine: json.loads((root/(engine+'.json')).read_text())
                for engine in ('redis', 'postgresql')}
    redis, pg = journals['redis'], journals['postgresql']
    assert redis['source_pins'] == pg['source_pins']
    assert redis['fixture_sha256'] == pg['fixture_sha256']
    assert redis['source_sha256'] == pg['source_sha256']
    assert redis['packages'] == pg['packages']
    for name, digest in redis['source_sha256'].items():
        assert hashlib.sha256((root/'sources'/name).read_bytes()).hexdigest() == digest
    module = redis['module_proof']
    assert module['module_version'] == 12
    assert module['module_revision'] == redis['source_pins']['module']
    assert module['packaged_sha256'] == module['loaded_sha256']
    build = json.loads((root/'build-proof.json').read_text())
    assert build['pins'] == redis['source_pins'] and build['driver_tree_clean']
    assert build['driver_library_sha256'] == redis['driver_library_sha256']
    assert build['module_proof'] == module
    assert any('143 passed; 0 failed; 8 ignored;' in line for line in build['rust_results'])
    verification = json.loads((root/'verification.json').read_text())
    assert verification['unit_suite_passed'] and verification['go_vet_passed']
    assert verification['verified_active_4x_qpf'] and len(verification['software_tests']) == 24
    assert verification['test_binary_sha256'] == build['test_binary_sha256']
    paths = {'redis': ('adbc_arrow', 'adbc_native', 'hset', 'hset_multi'),
             'postgresql': ('copy_text', 'copy_binary')}
    result = {'source_pins': redis['source_pins'], 'fixture_sha256': redis['fixture_sha256'],
              'timed_trials': 144, 'measured_trials': 126, 'discarded_warmups': 18,
              'cells': []}
    for engine, journal in journals.items():
        smoke = json.loads((root/(engine+'-smoke.json')).read_text())
        assert smoke['complete'] and len(smoke['trials']) == len(paths[engine])
        assert smoke['source_sha256'] == journal['source_sha256']
        assert {t['path'] for t in smoke['trials']} == set(paths[engine])
        assert all(t['validated'] for t in smoke['trials'])
        assert journal['complete'] and journal['rows'] == 10000 and journal['columns'] == 105
        assert len(journal['trials']) == len(paths[engine])*3*8
        assert journal['resources']['server_cpu_set'] == '0-3'
        assert journal['resources']['server_memory_gib'] == 16
        assert journal['resources']['client_cpu_set'] == '4-7'
        assert journal['resources']['client_memory_gib'] == 4 and not journal['resources']['swap']
        assert journal['driver_profile'] == 'fastest' and not journal['driver_flex']
        assert journal['arrow_insert_batch_rows'] == 'auto'
        assert int(journal['client_memory_events']['oom_kill']) == 0
        for boundary in ('preflight', 'postflight'):
            settings = journal[boundary]
            if engine == 'redis':
                assert settings['insert_limits'] == [1, 4096, 1048576, 65536]
                assert settings['query_performance_factor'] == {'active': True, 'scaling_factor': 4}
                assert settings['search'] == {'search-workers': 6}
                assert settings['aof_policy'] == 'appendfsync-always' and settings['data_persistence'] == 'aof'
                assert settings['native_aof'] == {'appendonly': 'yes', 'appendfsync': 'always'}
                assert settings['memory_size'] == 4*1024**3
                assert settings['sched_policy'] == 'mnp' and settings['conns'] == 32
                assert not settings['replication'] and settings['shards_count'] == 1
            else:
                assert all(settings[k] == 'on' for k in ('fsync', 'synchronous_commit', 'full_page_writes', 'ssl'))
        groups = defaultdict(dict)
        for trial in journal['trials']:
            key = trial['path'], trial['batch_rows']
            assert trial['repeat'] not in groups[key]
            assert trial['validated'] and trial['ack_seconds'] > 0
            assert trial['ready_seconds'] >= trial['ack_seconds']
            assert abs(trial['ready_seconds'] - trial['ack_seconds'] - trial['visibility_seconds']) < 1e-8
            assert trial['warmup'] == (trial['repeat'] == -1)
            assert trial['index_proof']['created_before_timing']
            assert trial['index_proof']['public_fields'] == 105
            if engine == 'postgresql':
                assert trial['index_proof']['valid_ready_indexes'] == 105
            else:
                assert len(trial['index_proof']['types']) >= 105
                commands = trial['commands']
                if trial['path'] == 'adbc_arrow':
                    assert 1 <= commands['arrow.hinsert.typed.if'] <= 79
                    if trial['batch_rows'] == 128:
                        assert commands['arrow.hinsert.typed.if'] == 79
                    else:
                        assert commands['arrow.hinsert.typed.if'] < 79
                if trial['path'] == 'adbc_native':
                    assert commands['multi'] == commands['exec'] and commands['exec'] >= 79
                    assert commands['fcall'] >= 10000
                if trial['path'] in ('hset', 'hset_multi'):
                    assert commands['hset'] == 10000 and not commands.get('fcall')
                    transactions = math.ceil(10000/trial['batch_rows']) if trial['path'] == 'hset_multi' else 0
                    assert commands.get('multi', 0) == commands.get('exec', 0) == transactions
            if trial['path'].startswith('adbc_') or engine == 'postgresql':
                assert trial['exact_typed_sql_validated']
            for boundary in ('preflight', 'postflight'):
                assert trial[boundary] == journal['preflight']
            groups[key][trial['repeat']] = trial
        assert set(groups) == {(path, n) for path in paths[engine] for n in (128, 1000, 10000)}
        for (path, n), samples in sorted(groups.items()):
            assert sorted(samples) == list(range(-1, 7))
            samples = [samples[i] for i in range(7)]
            result['cells'].append({'engine': engine, 'path': path, 'batch_rows': n,
                'commands': [v['commands'] for v in samples],
                'samples': 7, 'ack_median_seconds': statistics.median(v['ack_seconds'] for v in samples),
                'ready_median_seconds': statistics.median(v['ready_seconds'] for v in samples),
                'ack_min_seconds': min(v['ack_seconds'] for v in samples),
                'ack_max_seconds': max(v['ack_seconds'] for v in samples),
                'visibility_median_seconds': statistics.median(v['visibility_seconds'] for v in samples)})
    for n in (128, 1000, 10000):
        cells = [v for v in result['cells'] if v['batch_rows'] == n]
        fastest_pg = min((v for v in cells if v['engine'] == 'postgresql'),
                         key=lambda v: v['ack_median_seconds'])
        for cell in cells:
            cell['ack_ratio_to_fastest_copy'] = cell['ack_median_seconds']/fastest_pg['ack_median_seconds']
            cell['fastest_copy_path'] = fastest_pg['path']
    (root/'summary.json').write_text(json.dumps(result, indent=2)+'\n')
    for row in result['cells']:
        print(row['path'], row['batch_rows'],
              f"ack={row['ack_median_seconds']:.6f}s ready={row['ready_median_seconds']:.6f}s")


if __name__ == '__main__':
    main()
