# Validation

2026-12-02 (UTC), macOS arm64, Python 3.15.2 (CI uses 3.14). Base main `0bb7754c`, rebased onto `208a7c63`. See [intent](intent.md), [spec](spec.md), [plan](plan.md). Issue: [#754](https://github.com/redis/redis-adbc-driver/issues/754).

**Row counts behind the check.**
- SF 0.1, from the [2026-11-26 SF 0.1 record](../sf01-flex-suites/validation.md): TPC-H `supplier` 1,000; SSB `supplier` 200 and `customer` 3,000; TPC-DS `customer` 10,000.
- SF1, counted read-only with DuckDB 2.0.1 in the local SF1 sources: TPC-H `supplier` 10,000; SSB `supplier` 2,000; TPC-DS `customer` 100,000.
- Generating small sources to check more scales was not possible here: the sandbox's network policy blocks DuckDB's extension download.

**Before (main).** Setup with an SF 0.1 TPC-H source (`supplier` 1,000), no scale option, and `REDIS_ADBC_LIBRARY` pointing at a test library, with synthetic engines, wrote `scale_factor: 1`, `driver: 0.0.31`, and no library name or SHA-256. `test_provenance.py` against main's harness: 7 tests, 15 errors, since main has no scale option, scale check or library fields. Main also completed setup for the SF 0.1 source instead of refusing it.

**After.**
- `python3 -m unittest -v test_provenance`: 7 tests, OK.
  - An SF 0.1 load with the library override, through the repository's real `_driver_path`, records `scale_factor` 0.1, the supplier check, the library's file name, SHA-256 and `source`, GetInfo, and `driver_package` 0.0.31. It records no `driver` field and no path or secret.
  - The same source without `--scale-factor` is refused with one `suite_error` and no `metadata.json`.
  - A GetInfo failure is recorded with its URI redacted, and the connection is closed.
  - The scale rules, preparation at SF 0.1 into `tpch-sf0.1.duckdb`, both Redis routes' per-query provenance, the DuckDB worker's source path, and the scale reaching workers and `supervise.py`.
- `python3 -m unittest discover -s benchmarks/olap-release -p 'test_*.py'`, as CI runs it: 118 tests, OK, 1 skipped (`WorkerMemoryCgroupTests`, which CI runs in its own privileged container). After the rebase onto `208a7c63`, which adds #770's duckdb_adbc diagnostics: 124 tests, OK, 1 skipped.

**Not run:** no live Redis or SF load. The change affects metadata and source selection only, not timing or validation.
