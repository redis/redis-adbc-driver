# Plan

2026-12-04; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

Files:
- `go/semijoin_flex_keyed.go` (new): `flexKeyedSemiJoins`, `flexKeyedColumn`,
  `flexKeyedBuild`, `runFlexKeyedChunks` and `readFlexKeyedChunk`, with the
  cost constants and their provenance.
- `go/semijoin.go`: `semiBuilder.merge`; `keepResidualRow` split so that
  `keepResidualVals` decides a row from its values; the `keyedSemiJoins`
  counter.
- `go/query.go`: `scanMem` offers a join's probes to the keyed build before
  its by-cost whole builds.
- `go/execution_diagnostics.go`: `currentPhase` and `restorePhase`.
- `go/semijoin_flex_keyed_test.go` (new): the merge unit test.
- `go/semijoin_flex_keyed_integration_test.go` (new): the Flex-mode test.
- `docs/driver-reference.md`: the subquery row of the execution table.

Order:
1. **Profile Q21 on the EC2 Flex host** with main's library and a 900 s
   deadline: where the time goes (outer join vs build), and the cost of
   Search point-term unions, serial and concurrent.
2. **Implement** the merge, the keyed build and its hook; unit-test the merge
   and check that removing its residual or IN part fails the test.
3. **Profile Q21** with this change: phase, rows read, validation.
4. **Time Q21** with the harness's single-query protocol in ABBA order
   against main, with `bin/qpf-verify` before and after.
5. **Run the checks** on a temporary database of the same cluster:
   - the new Flex test, failing first with the hook removed;
   - the semi-join, subquery, Flex whole-build and shared-scan tests;
   - the unit-only pass, `gofmt` and `go vet`.

Not done here:
- **Q21's outer join** (about 15 s of the remaining time) is unchanged.
- **Other shapes.** Semi-joins over a scan's pages, non-integer first keys
  and joined bodies keep their whole builds on Flex.
- **Search point-term cost** on Flex (about 2 ms a term, serially) is the
  keyed build's limit; it is the server's.
