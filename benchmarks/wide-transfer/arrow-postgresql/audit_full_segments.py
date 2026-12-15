"""Offline audit of the full-width insertion-ordered matched EC2 campaigns."""
import hashlib
import json
from pathlib import Path
import statistics
import re

ROOT = Path(__file__).resolve().parent
RESULTS = ROOT / 'results-ec2-full-segment-2026-12-15'


def audit():
    campaigns = {}
    for host in ('wide-a', 'wide-b'):
        stages = {stage: json.loads((RESULTS / f'{prefix}{host}.json').read_text())
                  for stage, prefix in [('baseline', ''), ('scalar', 'scalar-'), ('scalar_hash_control', 'scalar-fallback-'), ('candidate', 'final-'), ('hash_control', 'fallback-')]}
        for stage, result in stages.items():
            assert result['status'] == 'complete' and result['source_clean']
            assert result['source_patch_sha256'] is None
            assert result['driver_patch_sha256'] is None and result['module_patch_sha256'] is None
            assert result['fixture']['rows'] == 100000 and result['fixture']['columns'] == 105
            assert result['fixture']['arrow_bytes'] == 98400000
            assert len(result['trials']) == 14
            for gate in ('preflight', 'postflight'):
                g = result[gate]
                assert g['distribution'] == 'Redis Software' and g['mode'] == 'RAM'
                assert g['qpf_active'] and g['qpf_scaling_factor'] == 4 and g['search_workers'] == 6
                assert g['shards'] == 1 and g['routing'] == 'mnp' and g['connections'] == 32
                assert g['database_memory_bytes'] == 4294967296 and g['eviction_policy'] == 'noeviction'
            for engine in ('redis_arrow', 'postgresql'):
                trials = [t for t in result['trials'] if t['engine'] == engine]
                assert len(trials) == 7 and sum(t['warmup'] for t in trials) == 1
                assert sorted(t['repeat'] for t in trials) == list(range(-1, 6))
                assert all(t['validated'] and t['rows'] == 100000 for t in trials)
                assert statistics.median(t['seconds'] for t in trials if not t['warmup']) == result['medians_seconds'][engine]
                if engine == 'redis_arrow':
                    for t in trials:
                        assert t['insertion_order_validated']
                        m = t['arrow_metrics']
                        native = stage in ('candidate', 'scalar')
                        assert (m['segment_project_rows'] == 100000) == native
                        assert (m['segment_project_pages'] > 0) == native
                        assert (m['hmget_pages'] == 0 and m['hgetall_pages'] == 0) == native
            resources = result['actual_server_resources']
            for key, cpus, limit in [('redis', '0-3', 16 << 30), ('postgresql', '0-3', 8 << 30), ('client', '4-7', 4 << 30)]:
                assert resources[key]['cpu_set'] == cpus and resources[key]['memory_bytes'] == limit
                assert resources[key]['memory_swap_bytes'] == limit
            assert result['host']['architecture'] == 'aarch64'
            assert result['host']['redis_tls'] and not result['host']['postgresql_tls']
        for key in ('harness_sha256', 'worker_sha256', 'generator_sha256', 'fixture', 'packages', 'host', 'timing'):
            assert all(v[key] == stages['baseline'][key] for v in stages.values()), key
        for resource in ('redis', 'postgresql', 'client'):
            assert len({v['actual_server_resources'][resource]['image_id'] for v in stages.values()}) == 1
        assert all(v['machine'] == stages['baseline']['machine'] for v in stages.values())
        def build_settings(result):
            return [re.sub(r'infoDriverVersion=[^\"]+', 'infoDriverVersion=VERSION', line) for line in result['compiled_go_modules']]
        assert all(build_settings(v) == build_settings(stages['baseline']) for v in stages.values())
        assert stages['candidate']['client_optimization_env'] == {}
        assert stages['hash_control']['client_optimization_env'] == {'REDIS_ARROW_TYPED_FILTER': '0', 'REDIS_ARROW_SEGMENT_PROJECT': '0'}
        for key in ('driver_sha256', 'module_sha256', 'driver_revision', 'module_revision'):
            assert stages['candidate'][key] == stages['hash_control'][key], key
        for key in ('driver_sha256', 'module_sha256', 'driver_revision', 'module_revision'):
            assert stages['scalar'][key] == stages['scalar_hash_control'][key]
        assert stages['scalar']['module_sha256'] == stages['candidate']['module_sha256']
        assert stages['hash_control']['read_only_fixture_reuse']
        evidence = json.loads((RESULTS / f'{host}-evidence.json').read_text())
        assert evidence['status'] == 'passed'
        assert not evidence['driver_tests']['skips'] and not evidence['driver_tests']['failures']
        assert 'TestSQLArrowFullInsertionSegment' in evidence['driver_tests']['passed_tests']
        assert 'TestSegmentArraysOwnershipNarrowingAndNulls' in evidence['driver_tests']['passed_tests']
        for key in ('module_protocol', 'typed_module_protocol', 'filter_segment_protocol', 'segment_acl_fallback', 'optional_acl_fallback', 'publication_acl_fallback'):
            assert evidence[key]['status'] == 'passed' and not evidence[key]['skips']
        profile = evidence['profile']
        assert profile['module_loaded_sha256'] == stages['candidate']['module_sha256']
        assert profile['driver_sha256'] == stages['candidate']['driver_sha256']
        assert profile['driver_revision'] == stages['candidate']['driver_revision']
        assert profile['profiling_disabled_after']
        assert profile['profiles']['automatic_insertion']['module_counters']['arrow_fields_read'] == 0
        assert profile['profiles']['hash_control']['module_counters']['arrow_fields_read'] == 10700000
        scalar_evidence = json.loads((RESULTS / f'scalar-{host}-evidence.json').read_text())
        failed = scalar_evidence['excluded_warmup']
        assert failed['status'] == 'failed' and failed['trials'] == []
        assert failed['excluded_warmup_output_validated_posthoc'] and failed['excluded_warmup_rows'] == 100000
        assert scalar_evidence['profile']['module_source_sha256'] == profile['module_source_sha256']
        campaigns[host] = {stage: result['medians_seconds'] for stage, result in stages.items()}
    # Across hosts, the exact frozen worker, harness, generator and source agree.
    a, b = (json.loads((RESULTS / f'final-{host}.json').read_text()) for host in ('wide-a', 'wide-b'))
    for key in ('harness_sha256', 'worker_sha256', 'generator_sha256', 'fixture', 'driver_revision', 'module_revision'):
        assert a[key] == b[key], key
    assert a['harness_sha256'] == hashlib.sha256((ROOT / 'benchmark.py').read_bytes()).hexdigest()
    cleanup = json.loads((RESULTS / 'cleanup.json').read_text())
    assert cleanup['owned_instances'] == cleanup['terminated_instances'] == 2
    assert cleanup['remaining_owned_root_volumes'] == cleanup['remaining_owned_network_interfaces'] == 0
    assert cleanup['existing_network_and_iam_preserved']
    return {'status': 'passed', 'wide_exports': 140, 'measured_exports': 120, 'warmup_exports': 20,
            'excluded_initial_telemetry_warmups': 2, 'excluded_warmup_outputs_validated_posthoc': True,
            'all_redis_insertion_order_validated': True, 'candidate_zero_row_hash_reads': True,
            'same_candidate_control_binaries_and_data': True, 'matching_timing_boundaries': True,
            'campaign_medians_seconds': campaigns}


if __name__ == '__main__':
    report = audit()
    (RESULTS / 'audit.json').write_text(json.dumps(report, indent=2) + '\n')
    print(json.dumps(report, indent=2))
