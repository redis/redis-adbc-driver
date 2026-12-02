# Intent

Requested 2026-12-02 (UTC) by the user ("work on all bugs", the open `bug` issues). Base: main `0bb7754c`, rebased onto `208a7c63`, which changes none of these files. Issue: [#753](https://github.com/redis/redis-adbc-driver/issues/753). See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Problem:
- **Ordinary shards** refuse `REDIS_SNAPSHOT_URI`, so the snapshot fixture (`newSnapshotHarnessOptions`) skips there.
- **Snapshot shards** set it, but `select_suite` kept only tests whose names contain `Snapshot`.
- So a test that uses the fixture under another name, such as `TestLiveSchema*`, `TestNativeReader*`, `TestManagedStatementTimeout*` or `TestManagedCandidatePagesBoundedAndComplete`, ran on no CI shard.

Outcome wanted, from #753:
- Every test that needs the snapshot fixture runs on some CI shard, unless it has its own opt-in gate.
- A script check fails when a new test would be skipped everywhere.
- Then run the newly selected tests once, fix or file what fails, and refresh `scripts/ci_go_timings.json`.

Decisions:
- **Select by what a test uses, found from the source,** rather than a hand-kept list or renaming about 100 tests. A list would need its own check against the source anyway.
- **Also check at run time.** The aggregate check compares ordinary shards' skips with the snapshot selection, so a test the scan misses fails CI instead of being skipped everywhere.
- **Keep the name rule.** Tests named `Snapshot` stay selected whether or not they use the fixture, so no test leaves the snapshot suite.
