"""Audit the complete A/B matrix and produce a compact review report."""
import argparse
import hashlib
import json
from pathlib import Path
import statistics


def audit(value):
    assert value['complete'] and value['original_policy_restored']
    expected = {(policy, columns, tagged, arm, repeat)
                for policy in ('aof', 'disabled') for columns in (3, 105)
                for tagged in ((True, False) if policy == 'aof' else (True,))
                for arm in ('baseline', 'candidate') for repeat in range(-1, 7)}
    actual = []
    for trial in value['trials']:
        assert trial['validated'] and trial['rows'] == 10000 and trial['backend'] == 'native'
        assert trial['arrow_profile'] == 'fastest'
        assert trial['seconds'] > 0 and trial['warmup'] == (trial['repeat'] == -1)
        actual.append(tuple(trial[k] for k in ('persistence', 'columns', 'tagged', 'arm', 'repeat')))
    assert len(actual) == len(set(actual)) and set(actual) == expected
    return value


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('directory', type=Path)
    args = parser.parse_args()
    root = args.directory
    value = audit(json.loads((root / 'trials.json').read_text()))
    manifest = json.loads((root / 'source-manifest.json').read_text())
    assert manifest['binaries_sha256'] == value['binaries_sha256']
    assert len(set(value['binaries_sha256'].values())) == 2
    assert manifest['controller_sha256'] == value['source_sha256']
    assert hashlib.sha256((root / 'sources/run.py').read_bytes()).hexdigest() == value['source_sha256']
    assert hashlib.sha256((root / 'candidate.patch').read_bytes()).hexdigest() == manifest['candidate_production_patch_sha256']
    for name, digest in manifest['candidate_source_sha256'].items():
        assert hashlib.sha256((root / 'sources' / name).read_bytes()).hexdigest() == digest
    assert json.loads((root / 'verification.json').read_text())['complete']

    lines = ['# Native source insert transactions — 2026-12-14', '',
             'Live-table ADBC `ExecuteUpdate` on a bound 10,000-row Arrow batch. '
             'Seven measured trials per cell after one excluded warmup; each invocation also inserts one untimed row to warm the execution pool. Rows and every public field '
             'validated independently outside timing. All public fields have Search indexes before loading. '
             'Times include driver conversion, registration checks, transfer and acknowledgment; '
             'they exclude setup, binding, input generation and full validation. '
             'Search catch-up is not an additional timing boundary in this driver API measurement.', '',
             '| Persistence | Fields | Keys | Parent median (s) | Candidate median (s) | Change |',
             '|---|---:|---|---:|---:|---:|']
    summary = []
    for policy in ('aof', 'disabled'):
        for columns in (3, 105):
            for tagged in ((True, False) if policy == 'aof' else (True,)):
                medians = {}
                for arm in ('baseline', 'candidate'):
                    samples = [t['seconds'] for t in value['trials'] if t['repeat'] >= 0
                               and (t['persistence'], t['columns'], t['tagged'], t['arm']) == (policy, columns, tagged, arm)]
                    assert len(samples) == 7
                    medians[arm] = statistics.median(samples)
                change = (medians['candidate'] / medians['baseline'] - 1) * 100
                summary.append(dict(persistence=policy, columns=columns, tagged=tagged, medians=medians, percent_change=change))
                lines.append(f'| {"AOF every write" if policy == "aof" else "Disabled"} | {columns} | '
                             f'{"Shared tag" if tagged else "Untagged"} | {medians["baseline"]:.4f} | {medians["candidate"]:.4f} | {change:+.1f}% |')
    lines += ['', 'Lower time is better. This is one native client and one fixture, not saturated capacity '
              'or a claim of statistical significance. Three fields comprise two BIGINTs and one VARCHAR; '
              '105 fields comprise 49 BIGINTs and 56 VARCHARs. Integers exceed 2^53 and are checked exactly.', '',
              'Parent and candidate use the identical frozen profile source. The parent is `3538ccb4`; '
              'the candidate applies only the archived production patch. One task-exclusive m7g.2xlarge '
              'host uses shared AWS hardware tenancy. Server CPUs 0–3 / 16 GiB; Linux client CPUs 4–7 / '
              '4 GiB, through a Docker published loopback port with verified TLS. Redis Software RAM '
              'has one primary, no replica, noeviction, active verified 4× QPF and six Search workers. '
              'Each durability phase is checked through management and the physical primary. '
              'AOF every write is restored in a finally block.', '',
              'The default fastest profile automatically enables transactions for native fallback batches with two or more keys sharing the '
              'same nonempty Redis hash tag, up to 128 rows and the existing 1-MiB request target. '
              'Standard retains ordinary pipelines. No additional opt-in, regrouping or reordering is required. Untagged/mixed-tag inputs retain plain pipelining; '
              'their measurements serve as an unchanged-path control. Packed Arrow commands and '
              'managed row functions already provide server execution batches and are unchanged.', '',
              'MULTI/EXEC permissions are required for eligible batches. Runtime errors do not roll '
              'back successful commands. A lost reply stops without replay, and acknowledged counts '
              'are lower bounds. Native go-redis may pipeline MULTI with its commands, so a rejected '
              'MULTI can leave independently applied writes; the driver does not retry that input. '
              'Do not add shared tags without considering shard concentration.', '',
              'The next source-backed module candidates are in [module development notes](../../module-next.md).', '',
              'All 96 trials (84 measured, 12 warmups) are in [trials.json](trials.json). '
              'See [verification](verification.json), [resources](resources.json), '
              '[source manifest](source-manifest.json), and [cleanup](cleanup.json).']
    (root / 'summary.json').write_text(json.dumps(summary, indent=2) + '\n')
    (root / 'README.md').write_text('\n'.join(lines) + '\n')
    print('Audited all 96 trials and wrote report.')


if __name__ == '__main__':
    main()
