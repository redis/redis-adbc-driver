"""Audit explicitly selected complete native suites without implying missing runs.

The first root is the baseline; the second is an intermediate driver control.
Requires all four engines and all four fully validated executions per query.
"""
import argparse
import json
from pathlib import Path
import re

from audit_ec2_results import audit, SUITES
from paired_report import select_suites


def audit_selected(baseline, control, control_revision, suites):
    if not __debug__:
        raise ValueError('selected-suite evidence auditing requires Python assertion checks; remove -O')
    if not isinstance(control_revision, str) or not re.fullmatch('[0-9a-f]{40}', control_revision):
        raise ValueError('control revision must be a full lowercase 40-digit source commit')
    selected = select_suites(suites)
    roots = [Path(baseline), Path(control)]
    pins = []
    for role, root in zip(('baseline', 'control'), roots):
        identities = {json.loads((root / suite / 'environment.json').read_text())['driver_source_commit']
                      for suite in selected}
        if len(identities) != 1:
            raise ValueError(f'{role}: driver source pins differ across selected suites')
        pin = identities.pop()
        if not isinstance(pin, str) or not re.fullmatch('[0-9a-f]{40}', pin):
            raise ValueError(f'{role}: invalid driver source commit')
        pins.append(pin)
    if pins[1] != control_revision:
        raise ValueError('control: driver source pin differs from --control-revision')
    result = audit(roots, suite_names=selected)
    per_pass = sum(SUITES[suite] for suite in selected) * 4 * 4
    result.update(
        scope={'selected_suites': list(selected),
               'omitted_suites': [suite for suite in SUITES if suite not in selected],
               'all_three_suites_complete': len(selected) == len(SUITES),
               'queries_per_pass': sum(SUITES[suite] for suite in selected),
               'engines_per_query': 4, 'validated_executions_per_engine': 4},
        baseline={'pass_name': roots[0].name, 'driver_source_commit': pins[0],
                  'validated_executions': per_pass},
        control={'pass_name': roots[1].name, 'driver_source_commit': pins[1],
                 'validated_executions': per_pass},
    )
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('baseline', type=Path)
    parser.add_argument('control', type=Path)
    parser.add_argument('--control-revision', required=True)
    parser.add_argument('--suites', nargs='+', choices=tuple(SUITES), required=True)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    result = audit_selected(args.baseline, args.control, args.control_revision, args.suites)
    args.output.write_text(json.dumps(result, indent=2, allow_nan=False) + '\n')
    print('Audited selected control executions:', result['control']['validated_executions'],
          '; baseline executions:', result['baseline']['validated_executions'],
          '; suites:', ', '.join(result['scope']['selected_suites']))


if __name__ == '__main__':
    main()
