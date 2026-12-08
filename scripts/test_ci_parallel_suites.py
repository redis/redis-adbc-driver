"""Protect fixture isolation, complete shard matrices and required gates."""
import itertools
import os
from pathlib import Path
import re
import subprocess
import tempfile
import textwrap
import unittest

WORKFLOW = (Path(__file__).resolve().parents[1] / '.github/workflows/test.yml').read_text()


def job(name):
    match = re.search(rf'^  {re.escape(name)}:\n(.*?)(?=^  [a-z][\w-]*:|\Z)',
                      WORKFLOW, re.MULTILINE | re.DOTALL)
    if match is None:
        raise AssertionError(f'Missing job {name}')
    return match[1]


class ParallelSuiteTests(unittest.TestCase):
    def test_mutating_suites_own_verified_fixtures_and_keep_architectures(self):
        for name, matrix in (('driver', 'matrix'), ('go_tests', 'go_matrix'),
                             ('snapshots', 'snapshot_matrix'), ('integrations', 'matrix')):
            with self.subTest(job=name):
                source = job(name)
                self.assertRegex(source, r'(?m)^    needs: coverage$')
                self.assertIn('matrix: ${{ fromJSON(needs.coverage.outputs.' + matrix + ') }}', source)
                self.assertIn('runs-on: ${{ matrix.runner }}', source)
                self.assertIn('fail-fast: false', source)
                self.assertIn('working-directory: go\n        run: make redis-up', source)
                self.assertRegex(source, r'if: always\(\)\n        working-directory: go\n        run: make redis-down')
                if name != 'driver':
                    self.assertNotIn('continue-on-error: true', source)
        for name in ('go_tests', 'snapshots'):
            self.assertIn('bash software-setup.sh --exec python3 ../scripts/ci_go_suites.py run', job(name))
            self.assertIn('if: always()\n        uses: actions/upload-artifact', job(name))
        self.assertIn('--shards 3', job('coverage'))
        self.assertIn('--shards 4', job('coverage'))

    def test_go_bridge_and_native_checks_run_independently(self):
        driver, snapshots, integrations, bridge, go_tests = (
            job(n) for n in ('driver', 'snapshots', 'integrations', 'bridge', 'go_tests'))
        self.assertNotIn('- name: Go tests', driver)
        self.assertNotIn('go test -v -count=1', driver)
        self.assertNotIn('GOEXPERIMENT=cgocheck2', driver)
        self.assertIn('GOEXPERIMENT=cgocheck2', bridge)
        self.assertIn('-race -gcflags=all=-d=checkptr=2 -tags driverlib ./pkg', bridge)
        self.assertNotIn('redis-up', bridge)
        self.assertIn('unset REDIS_SNAPSHOT_URI', go_tests)
        self.assertIn('--suite ordinary --shard "$SHARD" --shards "$SHARDS"', go_tests)
        self.assertIn('--suite snapshot --shard "$SHARD" --shards "$SHARDS"', snapshots)
        self.assertIn('export REDIS_SNAPSHOT_URI="${REDIS_URI:?verified Software fixture required}"', snapshots)
        self.assertNotIn('build-adbc-scanner', driver)
        self.assertIn('- name: Python analytics integrations', integrations)
        for name in ('Python ADBC validation', 'Native C Device CPU ownership and binding',
                     'Enforced SQL SELECT grants through Software RBAC',
                     'Native partitions over Software proxy TLS and independent RBAC'):
            self.assertIn(f'- name: {name}', driver)
        for moved in ('Ray worker datasource', 'Airflow integration', 'dlt integration on Redis Software'):
            self.assertNotIn(f'- name: {moved}', integrations)
        self.assertIn('uses: ./.github/actions/build-adbc-scanner', integrations)

    def test_bridge_gate_fails_on_any_gofmt_output_or_vet_finding(self):
        # Execute the actual step with stub tools: formatting output, a gofmt
        # error and each vet invocation's failure must all fail the gate.
        match = re.search(r'- name: Go formatting and vet\n        working-directory: go\n'
                          r'        run: \|\n((?:          .*\n)+)', job('bridge'))
        self.assertIsNotNone(match, 'bridge job must run gofmt and go vet')
        shell = textwrap.dedent(match[1])
        self.assertIn('gofmt -l .', shell)
        self.assertIn('go vet ./...', shell)
        self.assertIn('go vet -tags driverlib ./pkg', shell)
        self.assertIn('go vet -tags driverlib,duckdb ./pkg', shell)
        cases = [(dict(), True),
                 (dict(GOFMT_OUT='infoschema_test.go'), False),
                 (dict(GOFMT_CODE='2'), False),
                 (dict(VET_FAIL='./...'), False),
                 (dict(VET_FAIL='./pkg'), False),
                 (dict(VET_FAIL='driverlib,duckdb'), False)]
        for env, ok in cases:
            with self.subTest(env=env), tempfile.TemporaryDirectory() as bin_dir:
                stubs = {'gofmt': '[ -n "$GOFMT_OUT" ] && echo "$GOFMT_OUT"; exit "${GOFMT_CODE:-0}"',
                         'go': 'echo "$@" >> "$CALLS"; case "$*" in *"$VET_FAIL"*) [ -n "$VET_FAIL" ] && exit 1;; esac; exit 0'}
                for name, body in stubs.items():
                    path = Path(bin_dir) / name
                    path.write_text('#!/bin/bash\n' + body + '\n')
                    path.chmod(0o755)
                calls = Path(bin_dir) / 'calls'
                result = subprocess.run(['bash', '-e', '-o', 'pipefail', '-c', shell],
                                        env=dict(os.environ, PATH=f'{bin_dir}:{os.environ["PATH"]}',
                                                 CALLS=str(calls), **env),
                                        capture_output=True, text=True, timeout=5)
                self.assertEqual(result.returncode == 0, ok, result.stdout + result.stderr)
                if ok:
                    self.assertEqual(calls.read_text().splitlines(),
                                     ['vet ./...', 'vet -tags driverlib ./pkg',
                                      'vet -tags driverlib,duckdb ./pkg'])

    def test_original_check_names_wait_for_every_suite_and_verify_coverage(self):
        gate = job('linux')
        self.assertIn('name: linux-${{ matrix.arch }}-${{ matrix.environment }}', gate)
        self.assertIn("if: always() && needs.coverage.result == 'success'", gate)
        self.assertIn('needs: [coverage, bridge, go_tests, driver, snapshots, integrations]', gate)
        self.assertIn('matrix: ${{ fromJSON(needs.coverage.outputs.matrix) }}', gate)
        for name in ('bridge', 'go_tests', 'driver', 'snapshots', 'integrations'):
            self.assertIn('${{ needs.' + name + '.result }}', gate)
        self.assertIn('pattern: go-tests-${{ matrix.arch }}-${{ matrix.environment }}-*', gate)
        self.assertIn('scripts/ci_go_suites.py verify --reports go-results', gate)

    def test_gate_rejects_failure_cancellation_and_skips_in_every_upstream(self):
        # Execute the actual gate shell, including each upstream outcome position.
        match = re.search(r'        run: \|\n((?:          .*\n|\n)*)', job('linux'))
        shell = textwrap.dedent(match[1])
        keys = ('BRIDGE_RESULT', 'GO_RESULT', 'DRIVER_RESULT', 'SNAPSHOTS_RESULT', 'INTEGRATIONS_RESULT')
        cases = [('success',) * len(keys)]
        for index, outcome in itertools.product(range(len(keys)), ('failure', 'cancelled', 'skipped')):
            case = ['success'] * len(keys)
            case[index] = outcome
            cases.append(tuple(case))
        for results in cases:
            with self.subTest(results=results):
                result = subprocess.run(['bash', '-e', '-o', 'pipefail', '-c', shell],
                                        env=dict(os.environ, **dict(zip(keys, results))),
                                        capture_output=True, text=True, timeout=5)
                self.assertEqual(result.returncode == 0, all(r == 'success' for r in results))


    def test_cluster_api_suites_own_cluster_fixtures_and_check_known_failures(self):
        # #675: nightly/release/manual Cluster API shards, with their own gate.
        known = '--known-failures ../scripts/cluster_api_known_failures.txt'
        for name, matrix, suite in (('cluster_api_go_tests', 'cluster_api_go_matrix', 'ordinary'),
                                    ('cluster_api_snapshots', 'cluster_api_snapshot_matrix', 'snapshot')):
            with self.subTest(job=name):
                source = job(name)
                self.assertRegex(source, r'(?m)^    needs: coverage$')
                self.assertIn("if: needs.coverage.outputs.cluster_api_matrix != ''", source)
                self.assertIn('matrix: ${{ fromJSON(needs.coverage.outputs.' + matrix + ') }}', source)
                self.assertIn('fail-fast: false', source)
                self.assertIn('SOFTWARE_OSS_CLUSTER: "1"', source)
                self.assertIn('working-directory: go\n        run: make redis-up', source)
                self.assertRegex(source, r'if: always\(\)\n        working-directory: go\n        run: make redis-down')
                self.assertIn('bash software-setup.sh --exec python3 ../scripts/ci_go_suites.py run', source)
                self.assertIn(f'--suite {suite} --shard "$SHARD" --shards "$SHARDS"', source)
                self.assertIn(known, source)
                self.assertIn('if: always()\n        uses: actions/upload-artifact', source)
                self.assertNotIn('continue-on-error', source)
        self.assertIn('unset REDIS_SNAPSHOT_URI', job('cluster_api_go_tests'))
        self.assertIn('export REDIS_SNAPSHOT_URI="${REDIS_URI:?verified Software fixture required}"',
                      job('cluster_api_snapshots'))
        coverage = job('coverage')
        self.assertIn('ci_test_matrix.py --event "$EVENT" --cluster-api', coverage)
        self.assertIn('--coverage "$cluster" --shards 3', coverage)
        self.assertIn('--coverage "$cluster" --shards 4', coverage)
        # The proxy fixture's jobs and gate are unchanged.
        for name in ('go_tests', 'snapshots', 'linux'):
            # job() keeps the next job's leading comment: check only the YAML.
            source = '\n'.join(l for l in job(name).splitlines() if not l.lstrip().startswith('#'))
            self.assertNotIn('SOFTWARE_OSS_CLUSTER', source)
            self.assertNotIn('known-failures', source)
        gate = job('linux_cluster_api')
        self.assertIn("if: always() && needs.coverage.result == 'success' && "
                      "needs.coverage.outputs.cluster_api_matrix != ''", gate)
        self.assertIn('needs: [coverage, cluster_api_go_tests, cluster_api_snapshots]', gate)
        self.assertIn('matrix: ${{ fromJSON(needs.coverage.outputs.cluster_api_matrix) }}', gate)
        self.assertIn('pattern: go-tests-${{ matrix.arch }}-${{ matrix.environment }}-*', gate)
        self.assertIn('--known-failures scripts/cluster_api_known_failures.txt', gate)
        match = re.search(r'        run: \|\n((?:          .*\n|\n)*)', gate)
        shell = textwrap.dedent(match[1])
        keys = ('GO_RESULT', 'SNAPSHOTS_RESULT')
        for results in itertools.product(('success', 'failure', 'cancelled', 'skipped'), repeat=2):
            with self.subTest(results=results):
                result = subprocess.run(['bash', '-e', '-o', 'pipefail', '-c', shell],
                                        env=dict(os.environ, **dict(zip(keys, results))),
                                        capture_output=True, text=True, timeout=5)
                self.assertEqual(result.returncode == 0, all(r == 'success' for r in results))

if __name__ == '__main__':
    unittest.main()
