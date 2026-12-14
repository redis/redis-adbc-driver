# Plan

2026-12-02; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

Files:
- `go/query.go`: `visitSelectRows` and `visitRows`.
- `go/semijoin.go`:
  - `buildSemiJoin` streams its body and publishes the groups only on
    success;
  - adds `keepResidualRow` and `errSemiUnhashable`;
  - `residualsHold` reads kept entries;
  - `probeSemiJoin` records residual groups through `keepResidualRow`.
- `go/semijoin_build_test.go` (new): randomized kept-rows equivalence, with
  no Redis.
- `go/semijoin_build_integration_test.go` (new): streaming equivalence and
  early stop, in the default mode and with the Flex option.
- `docs/driver-reference.md`: the subquery row of the execution table.

Order:
1. **Profile Q21's pieces on SF1 Flex** with a main-equivalent build (see
   [intent](intent.md)). The l2 build is the one that runs out of memory.
2. **Trim the residual groups.** Write the randomized unit test, then
   `keepResidualRow`. Check that the test fails when the `>`/`>=` flip is
   removed.
3. **Stream the build.** Write the integration test, then confirm it fails
   with `visitSelectRows` forced onto `runSelect`, in both subtests.
4. **Run the checks:**
   - the semi-join and subquery suites, including `-race`;
   - the full package on the RAM test database;
   - the new Flex subtest on the Flex test database;
   - the unit-only pass, `gofmt` and `go vet`.
5. **Profile Q21 on SF1 Flex** with a library built from this tree.

Not done here:
- **Under 60 s.** Q21 still reads lineitem twice, once per build, serially on
  one Flex shard. It could share one scan between bodies over the same table,
  or read the build on parallel workers and merge per-worker groups. Kept
  entries merge by re-recording them, because they decide like all rows.
- **Streaming more inner sides,** for example ordered, limited or joined
  bodies. These keep `runSelect`.
