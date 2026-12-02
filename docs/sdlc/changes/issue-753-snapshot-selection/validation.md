# Validation

2026-12-02 (UTC), macOS arm64, Go 1.27.4, Python 3.15.2. Base main `0bb7754c`, rebased onto `208a7c63`. See [intent](intent.md), [spec](spec.md), [plan](plan.md). Issue: [#753](https://github.com/redis/redis-adbc-driver/issues/753).

**Before (main).** The six new tests in `test_ci_go_suites.py`, run against main's `ci_go_suites.py`: 4 errors (no scan or fixture argument) and 2 failures (no skip flag, and no verifier refusal).

**After.**
- `python3 -m unittest discover -s scripts -p test_ci_go_suites.py -v`: 13 tests, OK.
- **The scan on the repository** selects 453 tests in the root package. 126 of them lack `Snapshot` in their names.

**Cross-check against Go.** With every `REDIS_*` variable unset, `go test -json -count=1 -p 1 ./...` exited 0: 1,041 top-level tests passed and 1,054 skipped.
- **Missed by the old name rule:** of the tests that printed `REDIS_SNAPSHOT_URI` and skipped, in themselves or in a subtest, 405 in all, 104 were missing from the old snapshot selection. That matches #753's "about 100".
- **Missed by the new selection:** none of the 405.
- **The suite** grows from 475 to 601 tests.
- **Running the 126 alone without Redis:**
  - 104 skip on `REDIS_SNAPSHOT_URI`.
  - 21 skip on their own opt-in gate, such as a profile variable, `REDIS_FLEX_URI` or `REDIS_SNAPSHOT_FLEX`.
  - One, `TestUnmanagedArrowReplacePermissionPreflight`, passes without Redis. The scan over-selects it, so it now runs in both suites.

**Not run yet:** the newly selected tests against Redis. A disposable Software fixture was available, but it shares the local cluster with another session's TPC-H SF1 run, so it was not used. The run, its failures (#753 reports `TestManagedCandidatePagesBoundedAndComplete` seeing 4 Search queries against a limit of 3 on 2026-11-26) and refreshed timings are still open.

## Follow-up: the candidate-page bound

2026-12-02, with [#782](https://github.com/redis/redis-adbc-driver/pull/782).

**The failure.**
- **Locally,** `TestManagedCandidatePagesBoundedAndComplete` fails deterministically on a dedicated RAM test database (`redundant candidate queries: 4, maximum 3`).
- **In CI,** once selected, it sat in the snapshot shard that failed on #781 (shard 1) and on #782 (shard 2). Main's `94248c23` run also failed snapshot shard 1.
  - The placement comes from `ci_go_suites.py partition` on each PR's inventory.
  - The CI logs weren't readable from the sandbox.
- **Reproduced:** run locally, #782's shard 2 selection failed only this test.

**Cause: the test's bound predates #599.**
- The test was written in #408, when candidate pages were open-ended keyset pages.
- Since [#599](../snapshot-candidate-windows/spec.md), pages read bounded row-ID windows up to the table's row sequence, and "one open-ended tail page … completes the source".
- The test never ran with a snapshot fixture after that, so its bound was never updated.
- A log of its Search calls shows the windows `(0 8194]`, `(4097 8194]` and `(8193 8194]`, then the tail `(8194 +inf]`. That is exactly the windowed design, with no repeated page.

**Fix: the test, not the driver.**
- The test now counts the open-ended pages separately (`snapshotCandidateReads.tails`).
- Its bound on bounded windows is unchanged.
- It now also requires exactly one open-ended page.

**Mutation checks** (temporary edits to `snapshot_candidates.go`, reverted):
- With the row-sequence bound disabled, the test fails with 2 open-ended pages. That is the pre-#599 behavior.
- With an initial window of page/8, it fails with 6 windows against a maximum of 3.

**Runs.** All on the dedicated RAM test database:
- the fixed test passes;
- the 11 tests that use `snapshotCandidateReads` pass under `-race`;
- CI snapshot shard 2's 156-test selection (#782's inventory) passes under `-race`: 133 passed and 23 skipped, with no race reports. The skips are multi-shard cluster, opt-in profile and admin-permission tests. Before the fix, the same selection failed only this test.

