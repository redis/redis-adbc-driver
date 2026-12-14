# Plan

See [intent](intent.md), [spec](spec.md) and [validation](validation.md).

1. Trace the reported query on a local RAM fixture with execution diagnostics.
   It ran as a streamed snowflake join that read every customer. Demand flows
   only from dimension to fact, and the shape is chosen before the eager
   join's lookups.
2. Write the integration test (`TestSQLStreamedJoinSmallKeyedFactReadsFirst`)
   and confirm it fails before the change: no fact-first read, and every
   customer processed.
3. Add `readFactFirst` and `factKeyDemand` (`go/join_fact_first.go`) and wire
   them into `streamJoinPages` and `scanParallelDimension`. Add the unit tests.
4. Measure locally. The 1,000-key join still took 4.4 s. A CPU profile showed
   the time in `impliedJoinConjuncts`, cubic in the `IN` list's length.
   Capture `TestImpliedJoinConjunctsInListIsItself` failing (35.8 s), then fix
   it in a separate commit.
5. `gofmt`, `go vet` and the unit pass. Rebase onto `main` after #900 and
   #901 merge.
6. On EC2, RAM only (Software, 3 shards, 4x QPF): measure `main` against the
   change in ABBA order, with 10-, 100- and 1,000-row facts and larger-fact
   controls. Run one build with each commit alone for attribution.
7. Run the full Software suite (4 snapshot and 3 ordinary shards) on the
   change, then terminate the host.
8. Update the Joins row of `docs/driver-reference.md`.
