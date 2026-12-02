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
