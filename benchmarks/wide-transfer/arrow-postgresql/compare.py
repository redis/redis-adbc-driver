"""Audit the follow-up campaigns and unchanged fixture/module/timing contract."""
import argparse
import hashlib
import json
from pathlib import Path
import audit


def compare(root):
    phases = {'baseline': '', 'columnar': 'candidate-', 'typed': 'typed-'}
    result = {'status': 'passed', 'validated_full_exports': 84, 'measured_exports': 72,
              'hosts': {}, 'file_sha256': {}}
    identity = ['driver_revision', 'module_revision', 'module_sha256',
                'module_patch_sha256', 'harness_sha256', 'worker_sha256',
                'generator_sha256', 'fixture', 'packages', 'actual_server_resources', 'host']
    for host in ['wide-a', 'wide-b']:
        rows = {}
        for phase, prefix in phases.items():
            path = root / f'{prefix}{host}.json'
            rows[phase] = json.loads(path.read_text())
            audit.audit(rows[phase])
            result['file_sha256'][path.name] = hashlib.sha256(path.read_bytes()).hexdigest()
        original = rows['baseline']
        for phase, row in rows.items():
            assert all(row[k] == original[k] for k in identity), (host, phase, 'identity')
            assert row['read_only_fixture_reuse'] == (phase != 'baseline')
            for trial, before in zip(row['trials'], original['trials']):
                assert (trial['engine'], trial['repeat']) == (before['engine'], before['repeat'])
                if trial['engine'] == 'redis_arrow':
                    for key in ['rows', 'ipc_bytes', 'wire_batches', 'hmget_pages', 'hgetall_pages']:
                        assert trial['arrow_metrics'][key] == before['arrow_metrics'][key]
                    assert trial['arrow_metrics']['columnar_pages'] == (0 if phase == 'baseline' else 391)
        for phase, patch in [('columnar', 'driver-columnar.patch'), ('typed', 'driver-typed.patch')]:
            digest = hashlib.sha256((root / patch).read_bytes()).hexdigest()
            assert rows[phase]['driver_patch_sha256'] == digest
            if phase == 'typed':
                assert rows[phase]['patch_body_matches_applied_patch']
                body = bytes([10]).join(line for line in (root / patch).read_bytes().splitlines() if not line.startswith(b'index '))
                assert rows[phase]['source_patch_body_sha256'] == hashlib.sha256(body).hexdigest()
                assert rows[phase]['source_patch_sha256'] == hashlib.sha256((root / 'driver-typed-applied.patch').read_bytes()).hexdigest()
            else:
                assert rows[phase]['source_patch_sha256'] == digest
        checks = json.loads((root / f'{host}-verification.json').read_text())
        assert checks['status'] == 'passed' and checks['baseline_regression']['expected_failure']
        module = checks['module_profile']
        assert module['status'] == 'passed' and module['profile_flag_restored']
        assert not module['profiling_enabled_after'] and module['direct_hash_enabled']
        assert module['module_loaded_sha256'] == original['module_sha256']
        assert module['module_patch_sha256'] == original['module_patch_sha256']
        assert module['driver_sha256'] == rows['typed']['driver_sha256']
        supplement = json.loads((root / f'{host}-supplemental.json').read_text())
        assert supplement['status'] == 'passed' and supplement['skips'] == []
        assert set(supplement['passed_tests']) == {'TestUnmanagedArrowInputActualNULSoftware', 'TestUnmanagedArrowInputSchemaChecks'}
        profiles = {}
        for phase in phases:
            profile = json.loads((root / f'{phase}-{host}-profile.json').read_text())
            assert profile['client_cpu_set'] == '4-7' and profile['GOMAXPROCS'] == 4
            assert len(profile['samples']) == 5
            assert all(x['metrics']['rows'] == 100000 for x in profile['samples'])
            profiles[phase] = {k: profile[k] for k in ['median_allocated_bytes', 'median_allocations', 'median_diagnostic_seconds']}
        base = rows['baseline']['medians_seconds']['redis_arrow']
        final = rows['typed']['medians_seconds']['redis_arrow']
        pg = rows['typed']['medians_seconds']['postgresql']
        result['hosts'][host] = {'medians_seconds': {p: r['medians_seconds'] for p, r in rows.items()},
                                'redis_elapsed_reduction_percent': 100 * (1 - final / base),
                                'redis_to_postgresql_ratio': final / pg,
                                'profiles': profiles,
                                'allocated_byte_reduction_percent': 100 * (1 - profiles['typed']['median_allocated_bytes'] / profiles['baseline']['median_allocated_bytes']),
                                'allocation_count_reduction_percent': 100 * (1 - profiles['typed']['median_allocations'] / profiles['baseline']['median_allocations']),
                                'typed_test_skips': checks['typed_checks']['skips'],
                                'module_counters': module['module_counters']}
    return result


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('results', type=Path)
    args = parser.parse_args()
    print(json.dumps(compare(args.results), indent=2))
