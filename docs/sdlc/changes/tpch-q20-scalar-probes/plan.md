# Plan

2026-12-02; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

Files:
- `go/scalar_probe.go` (new): eligibility, sites, probing and memo filling.
- `go/bind.go`:
  - `execCache.scalarProbes` holds the per-executor probe state;
  - `subqueryMemoKey` is shared with `subqueryRows`;
  - planning resets `Subquery.scalar` and calls `planScalarProbe` after
    `planSemiJoin`.
- `go/sql.go`: adds the `Subquery.scalar` field.
- `go/semijoin.go`: `runSemiProbes` takes the counter it increments, so that
  scalar probes reuse its workers and recording. Adds
  `subqueryStats.scalarProbes`.
- `go/query.go`: the scan iterator's `keep` and the in-memory scan path call
  `probeScalar` for each site on each page.
- `go/scalar_probe_integration_test.go` (new): runs in the default mode and
  with the Flex option.
- `docs/driver-reference.md`: the subquery row of the execution table.

Order:
1. **Profile Q20's pieces on SF1 Flex** (see [intent](intent.md)).
2. **Implement the probe.** Reuse the semi-join batch runner. Keep the per-row
   memo as the single source of values.
3. **Write the test first-failing.** With `planScalarProbe` disabled, the four
   probing shapes fail on their work counts (602, 1,203, 601 and 1,203 per-row
   runs). Their results match either way.
4. **Make two review corrections:**
   - choose the most distinct probe column rather than the fewest;
   - restrict MIN and MAX to types whose equal values print alike.

   Both are covered by test cases.
5. **Run the checks:** focused and related suites, `-race`, the full package
   on the RAM test database, the Flex subtest on the Flex test database, and
   the unit-only pass.
6. **Profile Q20 on SF1 Flex** with a library built from this tree, compared
   with main208.

Not done here:
- **Making Q20's other pieces faster:** the serial partsupp read and the part
  LIKE filter.
- **Probing correlated scalars outside a scan's residual,** for example in the
  SELECT list.
