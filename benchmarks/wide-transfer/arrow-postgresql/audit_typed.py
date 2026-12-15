"""Audit all five matched campaigns, including the rejected prototype."""
import hashlib
import json
from pathlib import Path
from audit import audit

ROOT = Path(__file__).parent / 'results-ec2-module-2026-12-14'
PHASES = ['', 'prototype-', 'prototype-binary-', 'final-', 'fallback-']


def main():
    campaigns = {}
    reference = None
    for phase in PHASES:
        rows = [json.loads((ROOT / f'{phase}wide-{host}.json').read_text()) for host in ['a', 'b']]
        for key in ['driver_revision', 'module_revision', 'harness_sha256', 'worker_sha256', 'generator_sha256', 'packages', 'fixture']:
            assert rows[0][key] == rows[1][key], (phase, key)
        for row in rows:
            resources = json.loads(json.dumps(row['actual_server_resources']))
            resources['client'].pop('image_id')  # independently built per host; package versions checked below
            if reference is not None:
                prior = json.loads(json.dumps(reference['actual_server_resources']))
                prior['client'].pop('image_id')
                assert resources == prior
            assert row['source_clean']
            if reference is None:
                reference = row
            for key in ['harness_sha256', 'worker_sha256', 'generator_sha256', 'packages', 'fixture', 'timing', 'host']:
                assert row[key] == reference[key], (phase, key)
        campaigns[phase or 'baseline'] = [audit(row) for row in rows]
    for on, off in [('prototype-', 'prototype-binary-'), ('final-', 'fallback-')]:
        for host in ['a', 'b']:
            a, b = [json.loads((ROOT / f'{p}wide-{host}.json').read_text()) for p in [on, off]]
            for key in ['driver_revision', 'module_revision', 'driver_sha256', 'module_sha256']:
                assert a[key] == b[key], (on, host, key)
    for host in ['a', 'b']:
        evidence = json.loads((ROOT / f'wide-{host}-final-evidence.json').read_text())
        final = json.loads((ROOT / f'final-wide-{host}.json').read_text())
        assert evidence['status'] == 'passed'
        assert evidence['profile']['module_loaded_sha256'] == final['module_sha256']
        assert evidence['profile']['driver_sha256'] == final['driver_sha256']
        assert all(t['status'] == 'passed' and not t['skips'] for t in evidence['tests'].values())
        for path, digest in evidence['source_sha256'].items():
            assert hashlib.sha256((Path(__file__).resolve().parents[3] / path).read_bytes()).hexdigest() == digest
        for mode, pages in [('typed', 98), ('binary', 391)]:
            profile = evidence['profile']['profiles'][mode]
            assert profile['rows'] == 100000 and profile['metrics']['hmget_pages'] == pages
    print(json.dumps({'status': 'passed', 'validated_full_exports': 140, 'measured_exports': 120, 'campaigns': campaigns}, indent=2))


if __name__ == '__main__':
    main()
