# Plan

2026-12-02 (base main `0bb7754c`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. **Tests first,** then confirm they fail on main.
   - Extend the synthetic driver (`test_isolation.FAKE`): it accepts or rejects the option at `ATTACH`, and writes a planning file and two partition-read files per query, with plan literals and an index name.
   - Let `exercise_workers` take profile options.
   - Add `DuckdbAdbcDiagnosticsTests` in `test_diagnostics.py`: off by default; opted in with per-run counts only; an older driver; a failed validation's retention; the strict boolean; the run summary.
2. **Fix.**
   - In `diagnostics.py`: the reason text, the option and directory names, the partition-read statuses, `summarize_run` and `collect_run`.
   - In `isolation.py`: the profile check, the `ATTACH` option with a retry without it, per-run collection, the record reason and retention.
3. **Docs.** Update the harness README and amend the query-diagnostics spec.
4. **Verify.**
   - Run the harness suite as CI does.
   - Run one TPC-DS SF1 query with `--include-duckdb-adbc` and the option on, against the local Software Flex fixture, with a driver from current main.
