# Validation

2026-12-05; see [intent](intent.md), [spec](spec.md) and [plan](plan.md). Base: `main` `79835641`.

## Environment

- Client: macOS (Darwin 25.6.0, arm64) on the Docker Desktop published-port route, with telemetry disabled unless noted.
- Fixture: a dedicated `flex-setup.sh` database in its own Compose project, container and ports. Its setup verified Redis 8.8.0, `bigstore_version` 2, `search_on_bigstore`, 1 shard, 2048 MiB with 512 MiB in RAM, and 4x QPF on Software 8.2.6-58, sized as `flex-uri-suite.sh` sizes it.
- Both fixtures, Flex and the RAM one below, were removed after the runs.
- The GitHub Actions log of the failing run couldn't be read from this host (the managed allowlist blocks the log host), so the analysis started from the issue's text and the code.

## Probes that ruled out a miscount

Shell probes with `redis-cli` through the Software proxy:

- Cold rows: 200 fresh HASHes left until they were on disk, then `KEYS <key>*`, `EXISTS <key>` and `KEYS <key>*` again for each. None of the 200 gave a wrong count.
- Eviction churn: `memtier_benchmark` rewrote 90,000 random 10 KB values (about 900 MB against the 512 MB RAM tier, roughly 590,000 RAM evictions) while 20 rounds of 300 fresh HASHes were written and checked the same way 3 seconds later. None of the 6,000 rows gave a wrong count.
- The shard's uptime matched the fixture's creation, so no shard restart fell inside the runs.

## Full Flex suite runs before the fix

`flex-uri-suite.sh` with the diagnostics, one run at a time:

| Run | Diagnostics | Result | `TestACLSweep` |
|---|---|---|---|
| 1 | count details only | 1624 passed, 582 skipped; only the known `TestSQLTagLongValues` failed | passed; this version didn't log goroutines at the release |
| 2 | goroutines at the release (telemetry on) | 1625 passed, 582 skipped; only the known failure | passed; at the release, 91 idle usage-telemetry goroutines and one snapshot compactor that the test hadn't started |
| 3 | as 2, with `GODEBUG=tracebackancestors=3` | 1624 passed, 582 skipped; the known failure and `TestProcessGoroutinesSeesCompactor` failed | passed; the same compactor, `started under TestSQLStreamResults.func5` |

In run 3, the first version of the unit test failed because it counted every compactor in the process and found the leaked one before starting its own. The unit test now counts only its own compactor.

`TestSQLStreamResults.func5` is the subtest "closing the connection ends the stream", which Flex skips after opening its connection (see [spec](spec.md)). The issue's failure didn't recur in these runs. The leaked compactor was present, but its next step didn't land inside the test's window.

## Reproduction and cause

`TestSQLStreamResults` then `TestACLSweep` (`go test -count=1 -p 1 -run '^(TestSQLStreamResults|TestACLSweep)$' -v .` with the run's `test.env`):

- With the stream subtest at `main` (the leak) and the new compactor check, `TestACLSweep` failed at the check, deterministically, naming the compactor (`started under TestSQLStreamResults.func5`).
- With the check temporarily disabled and a 3-second wait after the pin's release:
  - With the leak, 3 seconds after the release, the forbidden row's `EXISTS` was 0 and both dropped tables had no keys left: the leaked administrator compactor had reclaimed both generations. The restricted sweep then found nothing and returned no error, so the test failed at its partial-permission check.
  - With the fix, after the same wait, `EXISTS` was 1, with 1 key left in the forbidden table and 20 in the public one. The test passed.
- The temporary wait and the disabled check were removed afterwards.

## The fix

- `gofmt -l .` in `go/`: no output. `go vet .`: no findings.
- `gofmt -l .` and `go vet ./...` again on the final code: no output, no findings.
- Unit-only pass on the final code, `cd go && env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`: every package passed (`go` in 35 s).
- `go test -count=10 -p 1 -run '^(TestSQLStreamResults|TestACLSweep|TestProcessCompactorsSeesCompactor)$' -v .` on the Flex fixture: 10 of 10 passed for each.
- Whole Flex suite, `flex-uri-suite.sh` with telemetry disabled (as CI runs it), 31 minutes: 1625 passed and 582 skipped. The only failure was the known `TestSQLTagLongValues`, and the checker passed. `TestACLSweep`'s compactor check passed, and the test logged no other goroutines running driver code at the release. Its test binary was built before the last edit, which changed only `sweptState`'s goroutine list (now summaries) and a comment.
- Final code, `go test -count=3 -p 1 -run '^(TestSQLStreamResults|TestACLSweep|TestProcessCompactorsSeesCompactor)$' -v .` on the Flex fixture: 3 of 3 passed for each.
- Default mode, final code: a dedicated `software-setup.sh` fixture (its own Compose project and ports; Redis 8.8.0, 3 shards on one node, RAM, noeviction, and the setup's 4x QPF gate passed), then `go test -count=3 -p 1 -run '^(TestSQLStreamResults|TestACLSweep|TestProcessCompactorsSeesCompactor)$' -v .` with `REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed` from `--exec`: 3 of 3 passed for each. There, the connection-close subtest ran to its own `Close` rather than skipping.

## Not covered

- The whole default-mode suites on Software, Community and Cluster API. Pull-request CI runs them, and `TestACLSweep`'s compactor check now fails in any of them if an earlier test leaves a connection open there. A static scan of the package's `db.Open` calls found no other connection left open on a skip or success path; the other unclosed opens are expected refusals, separate-process helpers, or connections closed on every path except a fatal failure.
- The GitHub Actions Flex suite. Its pull-request trigger doesn't include these test files; a `workflow_dispatch` run on the branch covers it.
