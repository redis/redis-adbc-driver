# Plan

2026-12-05; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

Files:
- `go/join_star_candidates.go`: `flexReaderPlanOn`'s `prove` flag;
  `flexReaderPlan` passes `e.outer == nil`.
- `go/join_fact_prefetch.go`: the prefetch passes `true`.
- `go/flex_correlated_demand_integration_test.go`: the hook also counts window
  queries; `TestSQLFlexCorrelatedJoinKeepsDemandLimit` lowers the window size
  and checks that its correlated runs send none.
- `docs/redis-flex.md`: correlated runs skip the join readers' windows.
- [#835's validation](../flex-union-batch-size/validation.md) and
  [#833's spec](../flex-aggregate-window-counts/spec.md): pointers to this
  record.

Work, in order:
1. Compare Q2's execution diagnostics, one build per main merge from
   `ad721b72` to `5984f285`, on the EC2 Flex host where the slowdown was
   measured (rewritten `lineitem`). Repeat on a host with a clean load. Each
   build runs Q2 twice on one connection and records the whole diagnostics
   sidecar and the database's command statistics.
2. Read the first slow merge's change for a per-run cost, and confirm it with
   the reference data: Q2's correlated runs, and the window counts per run.
3. Skip the windows in correlated runs. Extend the correlated integration
   test, and confirm that it fails without the skip.
4. Time Q2 with the harness's single-query protocol, main `44424e9d` against
   the fix, in ABBA order on both hosts, with active 4x QPF verified before
   and after each series.
5. Run the Flex integration tests on a separate, disposable test database on
   a third host, never a benchmark database, with no timing on that host.
6. After the merge: time TPC-DS SF1 Q32 and Q92, whose correlated subqueries
   are joins, with the same two builds in ABBA order. Load only their four
   tables into a separate schema beside a fleet host's TPC-H data.
