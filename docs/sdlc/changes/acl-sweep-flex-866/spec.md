# Spec

2026-12-05; see [intent](intent.md), [plan](plan.md) and [validation](validation.md).

## Cause

The subtest `TestSQLStreamResults/closing the connection ends the stream` (`go/stream_integration_test.go`) opens its own database and connection with the administrator URI. On Flex the query opens no Search cursor, so `skipFlexPlan` skips the subtest before its `conn.Close`. Nothing else closed that connection, so its snapshot compactor kept running, with administrator credentials, until the test process exited. In default mode the subtest reaches `Close`, which is why the test passed on RAM.

`TestACLSweep` stops only its own harness's compactor (`stopMatviewTestMaintenance`). It then drops two pinned tables, releases the pin, and expects a restricted sweep to leave the row it may not delete. An idle compactor steps every second and reclaims released, unreferenced data, so the leaked one deleted the dropped generations' rows, including the forbidden one, as soon as the pin was released. Which of the test's checks failed depended on when that step landed. Issue #866's line 193 failed when it landed between the `EXISTS` check and the final count.

The driver behaved as designed: an administrator's compactor may reclaim released data, and the restricted user's deletion was still refused. The defect was the test isolation.

## Changes

- `go/stream_integration_test.go`: the subtest registers cleanups that close its connection and its database right after creating them. `Close` is idempotent, so the subtest's own `Close` and its assertions are unchanged.
- `go/sweep_integration_test.go`:
  - After stopping the harness's compactor, `TestACLSweep` calls `awaitNoCompactors`. If any snapshot compactor in the test process is still running after 5 seconds (a compactor that was just stopped can show its frames briefly), the test fails, listing each one's stack summary. A connection that another test leaves open now fails `TestACLSweep` at once, with a message naming the leak, instead of intermittently at one of its counts. With `GODEBUG=tracebackancestors=3` the summary names the test that started it (`started under …`).
  - The count checks report what they found: the count, the `KEYS` and `SCAN` replies on each primary, whether the forbidden row exists, the generation's `d:`/`r:` graph fields, queue score and row directory size, the time since the release, and the other goroutines running driver code. The test also logs those goroutines at the release.
  - `processGoroutines`, `ownFrames`, `processCompactors` and `goroutineSummaries` read the process's goroutine stacks. Only a goroutine's own frames count, not the creators' stacks that `tracebackancestors` appends.
  - `TestProcessCompactorsSeesCompactor` (no Redis) starts and stops a compactor against an address nothing listens on, and checks that `processCompactors` sees it while it runs and not after it stops. It counts only the compactor its own goroutine created, so a compactor that another test leaves running can't fail it.
- `go/sql_integration_test.go`: `prefixKeys` returns the `KEYS <prefix>*` replies on every primary, unsorted and with duplicates; `prefixKeyCount` counts them.

No assertion was weakened, and the test isn't skipped or listed as a known failure.
