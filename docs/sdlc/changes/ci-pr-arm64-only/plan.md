# Plan

2026-12-04; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

## Files

- `scripts/ci_test_matrix.py`: event-only selection.
- `scripts/test_ci_test_matrix.py`: the selection tests.
- `.github/workflows/test.yml`: the coverage step and header comment.
- `.github/workflows/release.yml`:
  - the schedule;
  - the fixed `platforms` matrix, skipped on PRs;
  - the release-only Go suite and upload;
  - the trigger paths.
- `scripts/test_distribution.py`: the release workflow checks.
- `docs/sdlc/validation.md`: CI facts.

## Order

1. Measure billing and runner time for recent PR runs.
2. Change the selector and both workflows.
3. Rewrite the tests; check that the release tests fail on `main`.
4. Run the helpers job's Python checks, parse both workflows, then run the docs
   check.
5. Open the PR. Its own runs should show arm64-only Test jobs, and Release with
   `platforms` skipped.

## Remaining work

The first nightly runs after merge; see [validation](validation.md#not-run).
