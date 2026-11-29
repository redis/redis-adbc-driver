# Specification

Date: 2026-11-29. Status: implementation contract; review pending.
See [intent](intent.md), [plan](plan.md) and [validation](validation.md).

- The CI scanner build checks out `ec1f2c2c060599f746e8838da59ec17760fc3e5e`
  and builds it unmodified for the installed DuckDB 2.0.x tag. Remove
  `scripts/pin_adbc_scanner_source.py`, its test, the workflow step and path
  filters, and its entry in the binary-cache key. The cache key still changes
  because it hashes the action file.
- `python/tests/test_duckdb.py` adds a 2,000-row managed table (NULL strings,
  exact `DECIMAL(18,2)`) and reads it through a `READ_ONLY` attachment with
  DuckDB `threads = 4`: ordered full rows, a pushed range filter with
  aggregates, `IS NULL`, and a join of two attached tables. Results must be
  exact for both serial and partitioned scanner builds. Existing assertions stay
  unchanged.
- [DuckDB guide](../../../duckdb.md): name the pinned revision. Document
  automatic partitioned reads: eligibility, reader and connection bounds,
  `adbc.redis.partition_count`, the removed `scan_threads` option, and failure
  without fallback for non-`NOT_IMPLEMENTED` refusals. Also cover
  `enable_external_access`, `adbc_allowed_drivers` and credential masking.
- [OLAP harness README](../../../../benchmarks/olap-release/README.md): say
  that `duckdb_adbc_scan_threads` above one fails on `ec1f2c2c06` and later, and
  that default-profile results differ by recorded `extension_version`. Harness
  code is unchanged.
- [Upstream status](../../../upstream-submissions/status.md): record the merge of
  PR #22 and its maintainer revision, separately from the documentation counts.
- Acceptance: CI helper tests, workflow lint and docs-site checks pass.
  Our driver, on verified 4x QPF Software, partitions the scanner's generated
  query shapes and returns results identical to serial execution. CI's
  integrations job builds the pin and passes the DuckDB test.
