# Plan

2026-12-04 (base main `46d50b0f`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. Capture both issues as tests before the fix (`go/numeric_result_types_test.go`, `go/numeric_result_types_integration_test.go`): declared and executed SUM/AVG types and exact values at the BIGINT extremes, grouped, window, empty and `CREATE TABLE … AS` results; `ExecuteSchema` refusals for value-dependent columns (division, grouped SUM of a division, `STDDEV`, `EXTRACT`, a constant, an aggregate over no rows, `UNION ALL`, `RETURNING`), and exact fallbacks for statements that can't return rows.
2. Run them on an EC2 host against main to show they fail there.
3. Narrow the SUM/AVG types in `funcType` (`go/eval.go`, `avgNumericType`).
4. Add `resultShape`/`returnsNoRows`/`valueDependentColumn` (`go/returning.go`) and the refusal in `ExecuteSchema` (`go/statement.go`).
5. Update the tests that asserted the old types or the old `ExecuteSchema` fallback: `TestSQLEmptySchema`, `TestSQLAggFilter`, `TestSQLWindowAggregates`, `TestSQLWindowFunctions` (CTAS types), `TestSQLDecimalDivisionSchema`, the snapshot exact and index aggregate tests (`TestSnapshotRuntimeExactBigIntAggregates`, `TestSnapshotIndexAggregatesMergeVisibleGroups`), and the Flex star/union tests that print `SUM(bigint)` types. A search for the old types missed `TestSQLDecimalDivisionSchema` and the two snapshot tests; the full suite found them.
6. Document the types and the refusal in [the driver reference](../../../driver-reference.md).
7. Validate on the EC2 host: unit-only pass, `gofmt`, `go vet`, the complete Software suite in the CI shard layout with `ci_go_suites.py verify`, ADBC validation, the issues' Python reproductions against built libraries of main and of the fix, and the pgdiff harness tests.
8. Open a PR that closes both issues; address review and CI until it merges. Delete the EC2 resources afterwards.
