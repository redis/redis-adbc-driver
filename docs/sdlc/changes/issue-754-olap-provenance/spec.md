# Spec

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

**Scale factor** (`run.py`):
- `--scale-factor` takes a positive decimal (default `1`), kept exact as a `Decimal`. `supervise.py` passes it on when given, and `run_query` passes it to every engine and validation worker.
- The DuckDB source is `<suite>-sf<scale>.duckdb`: `tpch-sf1.duckdb` at SF1, as before, and `tpch-sf0.1.duckdb` at SF 0.1. A missing TPC-H or TPC-DS source is generated with `CALL dbgen(sf=<scale>)` or `dsdgen`. The DuckDB worker opens the same file.
- **Setup checks the source** right after preparation, before `prepared`, loading or `metadata.json`:
  - TPC-H `supplier` = 10,000 × SF, and SSB `supplier` = 2,000 × SF: the specifications' linear counts.
  - TPC-DS `customer` = 100,000 × SF below SF1 (10,000 measured at SF 0.1), and the TPC-DS specification's count at SF 1, 10, 100, 300, 1,000, 3,000, 10,000, 30,000 and 100,000. Any other TPC-DS scale is refused as unverified. A scale that gives a fractional row count is refused.
  - A mismatch emits `suite_error` and raises, naming the table, both counts and `--scale-factor`. The existing per-table count check then ties each loaded Redis table to the source.
- `metadata.json` records `scale_factor` (a number: `0.1`, or `1`) and `scale_factor_check` (`table`, `source_rows`, `expected_rows`). The `prepared` event carries `scale_factor`.

**Driver provenance:**
- `isolation.redis_library()` hashes the file that `adbc_driver_redis._driver_path()` returns, so `REDIS_ADBC_LIBRARY` first, as the package resolves it. It returns `file` (the base name), `sha256` and `source` (`REDIS_ADBC_LIBRARY` or `package`), never the path.
- `isolation.driver_info(conn)` keeps `vendor_name`, `vendor_version`, `driver_name`, `driver_version`, `driver_arrow_version` and `driver_adbc_version` from `adbc_get_info()`. A failure records `{"error": ...}`, passed through `safe_error`.
- **Setup:** `metadata.json` gets `driver_library`, `driver_info` (from the setup connection) and `driver_package` (the wheel's version, or null when it is not installed). `driver` is no longer written. A DuckDB-only run records nulls for the Redis fields.
- **Each query record:** `redis_worker.provenance` gets `redis_library` and `driver_info`. `duckdb_adbc_worker.provenance` gets `redis_library` and keeps `redis_library_sha256`.
- **Cleanup:** the setup connection is now opened inside the setup `try`, so a failure after connecting closes it and emits `suite_error`. The Redis worker closes its connection if `SET statement_timeout` fails.

**Unchanged:** timing, validation, the Flex gate, statuses, earlier fields other than `driver`, and committed records.

**Limitation:** a `make build` library reports the linked `VERSION` (default `v0.1.0`) as `driver_version`, so the SHA-256 is what identifies a source build.
