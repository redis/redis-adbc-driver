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


## Follow-up: the timings

2026-12-03, from main's Linux CI run of `d76ee305`
([run 47076585944](https://github.com/redis/redis-adbc-driver/actions/runs/47076585944)),
which includes #774 and #782.

**First Redis run of the new selection.** Both architectures' shard reports
passed `verify_reports`: ordinary 2,108 tests (457 skipped), snapshot 604 (91
skipped). On the snapshot shards, the 128 tests whose names lack `Snapshot`
had 106 passes, 22 skips (their own opt-in gates) and no failures on each
architecture.

**Refresh.** `ci_go_suites.py timings` over the 14 downloaded reports
(amd64 and arm64):
- snapshot: 66 → 104 entries, 40 added (for example
  `TestUnmanagedWideFullAggregateProjection`, 64 s). Two were dropped:
  `TestSharedSnapshotStreamOwnership` now takes 0.96 s, and
  `TestSnapshotBatchScriptCacheColdHotFlush` was deleted with the legacy
  script fallbacks in `94e123d6`.
- ordinary: 107 → 147 entries, 42 added (for example
  `TestSQLScalarProbeMatchesPerRowRuns`, 183 s). Two were dropped:
  `TestSQLQuotedNamedIndexes` now takes 0.98 s, and `TestSQLRBACSelect` skips
  on the shards. The `driver` job runs it with `REDIS_RBAC_TEST_API` and fails
  CI if it fails, so no coverage is lost.

**Placement check.** Partitioning this run's inventory with the old timings
reproduces its actual shard loads exactly. With the new timings, using each
test's measured time, the slowest shard becomes:

| Suite | Architecture | Old timings | New timings |
|---|---|---|---|
| ordinary (3 shards) | amd64 | 256 s | 259 s |
| ordinary (3 shards) | arm64 | 402 s | 310 s |
| snapshot (4 shards) | amd64 | 239 s | 231 s |
| snapshot (4 shards) | arm64 | 297 s | 272 s |

These are in-sample estimates from the run the timings came from; later runs
vary.

**Tests.** `python3 -m unittest discover -s scripts -p test_ci_go_suites.py`:
14 passed, including
`test_timings_keep_each_suites_slowest_architecture_and_refuse_incomplete_runs`
(maximum across architectures, rounding, the one-second floor, the output
shape `partition` reads, and refusal of an incomplete report set).
