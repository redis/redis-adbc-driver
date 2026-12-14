# Plan and evidence

2026-12-04. Base: `42ef6b47`. Status: diagnosed; no code change.
See [intent](intent.md) and [specification](spec.md).

1. Read the failing job's log and record the failure signature.
2. Compare the job's timings with its sibling jobs and with a passing nightly run.
3. Check, without Redis, whether the executor itself stops promptly on cancel.
4. Re-run the failed jobs on the same commit.
5. Note in [validation](../../validation.md) how to triage this kind of failure.

## Evidence

All runs are on GitHub-hosted runners (`ubuntu-24.04-arm` for arm64).
Times are each job's test-step duration from the Actions jobs API.

**Failure.** [Test run 47174992915](https://github.com/redis/redis-adbc-driver/actions/runs/47174992915),
attempt 1, head `8dd4cef9` (#793), job 144498780320
(`linux-arm64-software-cluster-snapshots-1`), `-race`:

```text
cancel_integration_test.go:127: failed 3.377093627s after the cancel, want under 1s: Cancelled: [redis] the query was cancelled (57014)
--- FAIL: TestSQLCancel/union (3.48s)
```

The status and SQLSTATE were correct; only the lag bound failed. In the same
run, `update` took 1.08 s (about 0.98 s after its cancel, just under the bound)
and `create_table_as` took 7.36 s.

**The runner was degraded.** In that run, this job's test step took 937 s; the
other 13 Go shard jobs took 361–759 s. The 2026-12-04 nightly
([run 47306079819](https://github.com/redis/redis-adbc-driver/actions/runs/47306079819))
took 290–750 s per shard. Compared with its amd64 sibling at the same commit
(job 144498780436, which passed), the failing job ran nearly every test slower:

| Test | arm64 (failed job) | amd64 sibling |
|---|---:|---:|
| `TestSQLCancel` | 13.94 s | 2.73 s |
| `TestSQLCompactIntegerTuples` | 57.98 s | 17.66 s |
| `TestSQLStreamResults` | 27.79 s | 12.70 s |
| `TestSnapshotUtilitySingleRowByteBoundary` | 8.93 s | 1.10 s |
| `TestUnmanagedCountDistinctSpillAndCleanup` | 19.30 s | 6.15 s |

**Normal runs.** In the amd64 sibling and in the nightly arm64 job
144949378498 (main `8c4bbe25`), every subtest that cancels after 100 ms,
`union` included, took 0.10–0.11 s.

**Executor check (local).** A temporary in-process test, not retained,
planned and ran the `union` case's SQL through the executor with no store,
under `-race` on macOS arm64. Uncancelled, the query took 6.8–9.1 s. Cancelled
at 100 ms, 250 ms, 500 ms, 1–7 s, it returned CANCELLED within 4.3 ms each
time. This covers the executor's row loops only. It does not cover the
statement layer that the CI test also measures: snapshot pin acquisition and
release, and the execution transport.

**Re-run.** Attempt 2 re-ran only the failed jobs on `8dd4cef9`.
Job 145183573724 passed from 16:15 to 16:27 UTC: `TestSQLCancel` 2.95 s,
`TestSQLCancel/union` 0.10 s, and the root package `ok` in 433.435 s. Both
"Require all Linux suites" gates then passed.

## Cause

Confirmed: a single degraded arm64 runner. Not confirmed: which step absorbed
the 3.3 s. One hypothesis is the statement layer. After the executor returns,
`snapshotPin.release` waits for the pin heartbeat to send its release command,
with a 5 s timeout ([snapshot.go](../../../../go/snapshot.go)). On a slow runner
or server, that round trip adds directly to the measured lag. The data above
does not distinguish this from a Go scheduling or memory stall on the runner.

## Review

Documentation only. No production code, test, timing bound, workflow or
supported environment changes. The `TestAdoptIndexFailure` failures on #801
and #804 are already fixed by `64227bad`; this record only cites them.
Maintainer approval is not inferred.
