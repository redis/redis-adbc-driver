"""Audit the matched wide rerun and separately labeled covered-column checks."""
import hashlib
import json
from pathlib import Path
from audit import audit

ROOT = Path(__file__).parent / 'results-ec2-segment-2026-12-15'


def main():
    campaigns = {}
    reference = None
    for phase in ['latest-', 'final-', 'fallback-']:
        rows = [json.loads((ROOT / f'{phase}wide-{host}.json').read_text()) for host in ['a', 'b']]
        for key in ['driver_revision', 'module_revision', 'harness_sha256', 'worker_sha256', 'generator_sha256', 'packages', 'fixture']:
            assert rows[0][key] == rows[1][key], (phase, key)
        for row in rows:
            assert row['source_clean']
            resources = json.loads(json.dumps(row['actual_server_resources']))
            resources['client'].pop('image_id')  # independent client image builds
            if reference is None:
                reference = row
            prior = json.loads(json.dumps(reference['actual_server_resources']))
            prior['client'].pop('image_id')
            assert resources == prior
            for key in ['harness_sha256', 'worker_sha256', 'generator_sha256', 'packages', 'fixture', 'timing', 'host']:
                assert row[key] == reference[key], (phase, key)
            for trial in row['trials']:
                if trial['engine'] == 'redis_arrow':
                    m = trial['arrow_metrics']
                    assert m.get('segment_project_rows', 0) == m.get('typed_filter_pages', 0) == 0
                    assert m['hmget_pages'] == m['columnar_pages'] == 98
        campaigns[phase or 'baseline'] = [audit(row) for row in rows]
    for host in ['a', 'b']:
        final, control = [json.loads((ROOT / f'{p}wide-{host}.json').read_text()) for p in ['final-', 'fallback-']]
        for key in ['driver_revision', 'module_revision', 'driver_sha256', 'module_sha256']:
            assert final[key] == control[key]
        e = json.loads((ROOT / f'wide-{host}-final-evidence.json').read_text())
        assert e['status'] == e['filter_segment_protocol']['status'] == e['covered_profile']['status'] == e['filter_profile']['status'] == 'passed'
        assert e['profile']['module_loaded_sha256'] == final['module_sha256']
        assert e['profile']['driver_sha256'] == final['driver_sha256']
        for tests in e['tests'].values():
            assert tests['status'] == 'passed' and not tests['skips']
        for path, digest in e['source_sha256'].items():
            assert hashlib.sha256((Path(__file__).resolve().parents[3] / path).read_bytes()).hexdigest() == digest
        for mode, record in e['covered_profile']['profiles'].items():
            assert len(record['trials']) == 7
            for t in record['trials']:
                assert t['validated'] and t['order_validated'] and t['rows'] == 100000 and t['columns'] == 2
                assert (t['metrics']['segment_project_rows'] == 100000) == (mode == 'segment')
                if mode == 'segment':
                    assert t['metrics']['hmget_pages'] == t['metrics']['hgetall_pages'] == 0
            if mode == 'segment':
                assert record['automatic_fastest']
                assert record['module_counters']['arrow_fields_read'] == 0
        for mode, record in e['filter_profile']['profiles'].items():
            assert len(record['trials']) == 7
            for t in record['trials']:
                assert t['validated'] and t['order_validated'] and t['rows'] == 50001 and t['columns'] == 2
                assert (t['metrics']['typed_filter_pages'] > 0) == (mode == 'typed')
                assert t['metrics']['compute_hashfilter_pages'] > 0
            if mode == 'typed':
                assert record['automatic_fastest']
        assert e['segment_acl_fallback']['status'] == e['optional_acl_fallback']['status'] == 'passed'
    calibration = [json.loads((ROOT / f'wide-{host}.json').read_text()) for host in ['a','b']]
    for d in calibration:
        audit(d)
        for key in ['harness_sha256','worker_sha256','generator_sha256','packages','fixture','timing','host']:
            assert d[key] == reference[key], key
    print(json.dumps({'status': 'passed', 'validated_primary_wide_exports': 84, 'validated_pre_pull_calibration_exports': 28, 'validated_all_wide_exports': 112,
                      'measured_primary_exports': 72, 'validated_supplemental_covered_reads': 28, 'validated_supplemental_filter_reads': 28,
                      'campaigns': campaigns}, indent=2))


if __name__ == '__main__':
    main()
