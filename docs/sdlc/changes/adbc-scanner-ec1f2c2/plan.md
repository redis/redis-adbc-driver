# Plan

Date: 2026-11-29. Status: steps 1–5 done locally; step 6 pending CI.
See [intent](intent.md), [spec](spec.md) and [validation](validation.md).

1. Compare `b7cd0afb...ec1f2c2c06` upstream: overlay, partition scans,
   option handling, security settings, workflow toolchain (vcpkg unchanged at
   `84bab45d`).
2. Bump `.github/actions/build-adbc-scanner/action.yml`; delete the source-pin
   script and test; update `.github/workflows/test.yml`.
3. Extend `python/tests/test_duckdb.py` for partitioned `READ_ONLY` reads.
4. Update `docs/duckdb.md`, `benchmarks/olap-release/README.md` and
   `docs/upstream-submissions/status.md`.
5. On a dedicated Software fixture with verified 4x QPF, run the scanner's
   generated SQL through `ExecutePartitions` / `ReadPartition` on independent
   connections. Run the CI helper tests, actionlint and the docs-site checks.
6. CI: the integrations job builds `ec1f2c2c06` on Linux and runs the DuckDB
   test against its own verified Software database.
