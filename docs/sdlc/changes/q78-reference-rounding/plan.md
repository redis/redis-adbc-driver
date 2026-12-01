# Plan

2026-12-01 (base main `a3ed3db0`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. Read how the validator compares the DuckDB reference with each engine's result files (`validate_files`, `sorted_rows`, `validation_worker`) and how the coordinator records validation (`run_query`).
2. Add the failing tests first, using Q78's two SF1 tie rows:
   - the rule;
   - `validate_files`;
   - the validator per engine and query;
   - the record sanitizer and metadata;
   - three coordinator tests through the synthetic engines, extended to return Q78-shaped rows and to export another suite's query.

   Record the failures on main's harness.
3. Implement:
   - `tpcds_q78_ratio`, `REFERENCE_CORRECTIONS` and `POSTGRESQL_ENGINES`;
   - the reference-only `transform` in `sorted_rows`, and the count from `validate_files`;
   - the validator detail, the coordinator record and setup metadata.
4. Run the harness test suite, and mutate each guard.
5. Document the correction in the harness README.
6. Run TPC-DS SF1 Q78 on the Software Flex fixture with this harness, after its setup count check and compaction gate.
7. Record the results in [validation](validation.md) and open the PR for #749.
