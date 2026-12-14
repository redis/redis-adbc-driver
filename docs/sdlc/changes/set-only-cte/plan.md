# Plan

2026-11-29 (base main `88a59736`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. Read how a WITH query is materialized (`materialize`, `runSelect`) and how the existing streamed DISTINCT is limited: single tables, at most 2M input rows.
2. Extend `recursionCheck`'s reference probe with set references (`setSemanticsBody`), and record set-only WITH queries in `noteInlineFacts`.
3. Add `distinctSetRows`: stream the WITH query's rows, joins through `scanPages` with `streamJoin`, keeping each distinct row once.
4. Add `set_cte_test.go`: references that are set references, and those that are not (main FROM, scalar subquery, aggregate, grouping, `LIMIT`, window, derived table, set operation, shadowing).
5. Add `TestSQLSetOnlyCTEMaterializesDistinctRows` in RAM and Flex modes: a Q95-shaped query against results computed in Go. Check the set path ran and dropped duplicates, and that a bag reference keeps every row. Run it before join relations were admitted, and record the failure.
6. Run the CTE, subquery, semi-join and DISTINCT integration tests, and the unit-only suite.
7. Run all 99 TPC-DS queries at SF 0.1, and profile Q95 at SF1 on Flex.
