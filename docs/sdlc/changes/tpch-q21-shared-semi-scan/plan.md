# Plan

2026-12-02; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

Files:
- `go/semijoin.go`: `buildSemiJoin` tries a shared build first; its per-row
  logic moves to `semiBuilder` (`add`, `finish`); `semiJoin.siblings`; the
  `sharedSemiJoins` counter.
- `go/semijoin_shared.go` (new): `linkSemiSiblings`, `sharedSemiBody`,
  `sameSemiTable`, `plainSemiScan` and `buildSharedSemiJoins`.
- `go/exec.go`: link the siblings once a SELECT's WHERE clause is bound.
- `go/semijoin_shared_scan_integration_test.go` (new): default and Flex
  subtests.
- `docs/driver-reference.md`: the subquery row of the execution table.

Order:
1. **Write the integration test** and confirm it fails on main: the inner
   table is read twice.
2. **Implement** the builder refactor, the sibling links and the shared scan.
3. **Mutation checks:** fail all bodies on one failure; keep the trigger's
   predicate on the shared scan.
4. **Run the checks:**
   - the semi-join and subquery suites under `-race` on the RAM test database;
   - the Flex subtests on the Flex test database;
   - the full package on the RAM test database;
   - the unit-only pass, `gofmt` and `go vet`.
5. **Profile Q21 (and Q4) on SF1 Flex** against main's library.

Not done here:
- **A faster lineitem read.** The remaining one could run on parallel workers
  and merge per-worker groups, but one reader already saturates the shard's
  main thread.
- **Sharing with non-eager siblings,** whose adaptive strategy may never build
  them whole.
