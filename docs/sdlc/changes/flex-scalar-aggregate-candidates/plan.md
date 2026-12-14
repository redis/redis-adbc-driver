# Plan

2026-12-09 (base main `177990fe`); see [intent](intent.md), [spec](spec.md),
[validation](validation.md).

Files:
- `go/parallel_aggregate.go`: the coordinator's candidate read, candidate
  chunk workers, per-chunk partials merged in row-ID order, directory workers
  without their own discovery, plan diagnostics.
- `go/partitioned_aggregate.go`: `flexAggregateCandidates`' doc comment names
  its second caller.
- `go/flex_scalar_aggregate_candidates_integration_test.go` (new):
  `TestSQLFlexScalarAggregateCandidates`.
- `docs/redis-flex.md`, `docs/worker-autotuning.md`,
  `docs/driver-reference.md`: the ungrouped aggregate's row source.

Order:
1. Read the pilot's Q2 and Q8 execution records, the grouped aggregate's
   candidate and window-count records, and the directory aggregate's.
2. Write `TestSQLFlexScalarAggregateCandidates` and run it against main's
   driver on a dedicated `flex-setup.sh` fixture; record the failure. It
   models Q2 at test scale: a 40,000-row table whose `adv <> 0` keeps 6,667
   rows, with a worker's own budget lowered to 1,000 rows (Q2's set is over
   131,072). It checks:
   - four workers and one worker read the complete candidates (two Search
     queries, a count and a fetch), at most a third of the rows, with every
     integer result equal to a count of the generated data and every result
     equal to a RAM table's;
   - an unpushed conjunct (`a = id`) is rechecked on the fetched candidates;
   - over a lowered shared budget, exact directory ranges with one Search
     query (the coordinator's count);
   - a broad range in 4,096-row-ID windows: the windows prove the refusal in
     their first wave, without the complete count or worker counts;
   - after an UPDATE and a DELETE (an overlay, not pushed to Search), exact
     directory ranges with the oracle's rows.
3. Implement, and run the test to a pass.
4. Run the unit-only pass, `gofmt`, `go vet`, the full `make -C go
   test-flex-uri` on the dedicated fixture (exactly the listed known
   failures), the new test under `-race`, and the snapshot directory
   aggregate tests with `REDIS_SNAPSHOT_FLEX=true` on that fixture.
5. Time Q2's shape at production budgets on the fixture, main against the
   change, with Q2's set between a worker's budget and the shared one.
