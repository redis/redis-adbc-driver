# Spec

2026-12-04; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Test workflow

- `scripts/ci_test_matrix.py --event <event>` returns one `software-cluster`
  row:
  - for `pull_request`, arm64 (`ubuntu-24.04-arm`);
  - for every other event, both amd64 (`ubuntu-24.04`) and arm64.
- The script no longer reads the PR diff, and it has no `--base`, `--head` or
  `--suite`.
- The coverage job checks out without full history.
- The shard matrices still come from `ci_go_suites.py matrix --coverage`.
  A PR therefore runs 3 ordinary and 4 snapshot shards on arm64. The nightly run
  is unchanged: 24 jobs.

## Release binaries workflow

- **New schedule:** nightly at 09:47 UTC, 30 minutes after Test.
- **Distribution installs:** the `platforms` job has a fixed matrix of 5
  images × 2 architectures and is skipped for `pull_request`. The
  `distribution` job no longer computes it.
- **Go suite:** the `Test (Redis Software)` step in `linux` runs only for
  `release` and `workflow_dispatch`. Test owns it on PRs and nightly.
- **Upload:** the `upload` job runs only for `release` and `workflow_dispatch`.
  A nightly run must not try to attach `v0.0.0-dev` assets or record PyPI
  metadata. `publish-pypi.yml` already ignores other runs.
- **PR trigger paths:** they no longer include `scripts/ci_test_matrix.py` and
  its test, which the workflow no longer uses.

## Checks

- `scripts/test_ci_test_matrix.py`:
  - PRs get arm64 only;
  - other events get both architectures;
  - the CLI selects by event and requires `--event`;
  - Test keeps its schedule.
- `scripts/test_distribution.py`, which the Release `distribution` job runs:
  - the `platforms` job is skipped on PRs and has the full matrix;
  - the workflow has a schedule;
  - upload and the Go suite are limited to releases and manual runs.

  These tests fail against `main`'s `release.yml`.

## Risks

- Main has no required checks, so removing PR jobs blocks no merge. A later
  branch-protection rule requiring an amd64 or distribution job would never be
  satisfied on PRs.
- A nightly release run starts only after merge, and a scheduled run can't be
  triggered by hand.
