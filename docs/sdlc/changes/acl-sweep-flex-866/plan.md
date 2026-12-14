# Plan

2026-12-05; see [intent](intent.md), [spec](spec.md) and [validation](validation.md).

## Files

- `go/sweep_integration_test.go`: `TestACLSweep`'s count checks and compactor check, the `sweptState` and goroutine diagnostics, and `TestProcessCompactorsSeesCompactor`.
- `go/sql_integration_test.go`: `prefixKeys`, which `prefixKeyCount` now counts.
- `go/stream_integration_test.go`: cleanups that close the connection-close subtest's connection and database.
- This change record.

## Order

1. Read the test, the harness helpers it uses, and every code path that reclaims snapshot data or starts a snapshot compactor.
2. Add the diagnostics, and a unit test that the goroutine scan recognizes a running compactor.
3. On a dedicated local Flex fixture (`flex-setup.sh` with its own Compose project, container name and ports, sized as `flex-uri-suite.sh` sizes it):
   - run `TestACLSweep` alone, then 40 times;
   - check whether `KEYS` counts a row on disk correctly after `EXISTS` loads it;
   - run the whole `REDIS_URI` suite with `flex-uri-suite.sh`.
4. Fix the test or the driver according to what the runs show, or, if the failure doesn't recur, keep the diagnostics and leave the issue open for the next occurrence. The third full run named the cause (see [spec](spec.md)); reproduce it with the fix reverted, show that the leaked compactor removes the rows, then run the fix 10 times and in a whole-suite run.
5. `gofmt -l`, `go vet .`, the unit-only pass, and a default-mode run of the test.
6. Record the results in [validation](validation.md).
