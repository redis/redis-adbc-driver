# Validation

2026-12-04; base `main` (`14ddc2a7`); see [intent](intent.md), [spec](spec.md),
[plan](plan.md).

## Cost before the change

`GET /repos/redis/redis-adbc-driver/actions/runs/<id>/timing` reported
`"billable": {"UBUNTU": {"total_ms": 0}}` for recent PR runs of Test, at 24 and
48 jobs. Job durations from the jobs API for the last six successful PR runs
of Test:

| Run | Jobs | Runner-minutes | Wall clock | Longest queue wait |
|---|---|---|---|---|
| 47236443473 | 24 | 189 | 16 min | 0.1 min |
| 47228886798 | 24 | 169 | 11 min | 0.1 min |
| 47225896665 | 24 | 173 | 14 min | 0.1 min |
| 47225807838 | 13 | 80 | 12 min | 0.1 min |
| 47203076024 | 24 | 167 | 13 min | 0.1 min |
| 47198509955 | 24 | 166 | 14 min | 0.1 min |

The 13-job run was a routine PR on amd64 only. A sensitive PR in Release
binaries also ran 10 distribution installs.

## Expected jobs per PR push

| Workflow | Before (sensitive PR) | After (any PR) |
|---|---|---|
| Test | 24: coverage, helpers, 11 per architecture | 13: coverage, helpers, 11 on arm64 |
| Release binaries | builds, macOS, wheel clients, 10 distribution installs | the same, without the 10 installs |

The nightly runs keep both architectures: Test still has 24 jobs, and Release
binaries now runs nightly with all 10 installs.

## Local checks

- `python3 -m unittest` passed for every Python step of the Test `helpers`
  job:
  - `test_ci_apt_retries`, `test_ci_test_matrix`, `test_ci_parallel_suites`;
  - `test_ci_go_suites`, `test_integration_registry`, `test_acceptance_runner`;
  - `test_cluster_ready`, `test_check_wheel_libraries`, `test_install_driver`;
  - `test_software_setup_exec`, `test_software_bootstrap_http`.

  `test_distribution` passed too.
- The two new `ReleaseWorkflowTests` fail against `main`'s `release.yml`
  (2 of 2) and pass with this change.
- `ci_go_suites.py matrix` with the PR selection gives 3 arm64 ordinary shards.
  With the nightly selection it gives 8 snapshot shard jobs.
- Both workflows parse with PyYAML:
  - each has `schedule`, `release`, `workflow_dispatch` and `pull_request`
    triggers;
  - `platforms` has 10 matrix entries and is skipped on PRs;
  - `upload` is limited to `release` and `workflow_dispatch`.
- `scripts/check_docs.py` and `git diff --check` passed.

## Not run

- `actionlint`, which isn't installed here.
- The PR's own runs. They are the live check of the PR side: Test on arm64
  only, and Release binaries with `platforms` skipped.
- The first nightly runs of both workflows. They run only on `main` after
  merge, and a scheduled run can't be started by hand. A manual Release run
  would publish to its tag, so it isn't a substitute.
