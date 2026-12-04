# Plan

2026-12-04; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

Files:
- `go/flex_window_counts.go` (new): `flexCandidatesOverBudget`,
  `flexWindowsOverBudget`, `flexWindowQuery`, `flexWindowOrder`,
  `flexWindowUnion`.
- `go/partitioned_aggregate.go`: `flexAggregateCandidates` tries the windows
  before the complete count; the plan diagnostics report them.
- `go/flex_window_counts_test.go` (new): window coverage, order, union
  detection, early proof, no refusal within the budget (including a budget
  of exactly the set, and a set clustered in the last windows), the
  small-set stop, inconclusive and error replies, cancellation, and per-source
  key bytes.
- `go/flex_parallel_reads_integration_test.go`
  (`TestSQLFlexPartitionedAggregateCandidates`): with 8,192-row windows, a
  small filter is counted in one wave and then exactly; a Q1-shaped filter
  over a lowered budget is refused in fewer than all 17 windows, reads every
  row and returns RAM's rows; with default windows the table is counted whole.

Order:
1. **Measure first.** Time the complete count, its complement and windowed
   counts with `redis-cli` on the EC2 Flex host; profile Q1 on main (shard
   threads, NVMe, client cgroup, management statistics).
2. **Write the tests** of the proof's safety (a set within the budget is
   never refused) and its cost (a few waves for Q1's shape).
3. **Implement**, then time main, windows only, and windows with the row-batch
   read on the host in alternating order, with QPF checks before and after.
4. **Run the checks:** unit-only pass, `-race` on the new tests, `gofmt`,
   `go vet`, `genfunctions -check`, the focused Flex tests and the ordinary
   suite on a disposable local Redis Software fixture, and a mutation check
   (overlapping windows fail the safety tests).

Not done here:
- **Join readers' counts.** `flexReaderPlan` and
  `fetchCompleteFlexCandidates` count broad filters whole too (TPC-H Q3 and
  Q10's shapes); the same proof could apply there.
- **Fewer or cheaper row reads.** Q1 still reads all of lineitem from one
  shard. Server-side aggregation needs per-segment mask proofs that Flex mode
  does not establish ([intent](intent.md)).
