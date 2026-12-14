# Validation

Date: 2026-11-29. Source: `4ff23edc` plus this change. Author: Claude Code;
agent verification is not human approval.
[Intent](intent.md), [specification](spec.md), [plan](plan.md).

## Upstream state (GitHub REST, 2026-11-29)

| Item | State |
|---|---|
| `v2.0` head | `ec1f2c2c06`; 17 commits ahead of `b7cd0afb`, 0 behind |
| PR #22 | Merged 2026-11-29T20:53Z; maintainer commit `ca00ea1e67` made selection automatic and removed `scan_threads` |
| Distribution and driver-test runs for `ec1f2c2c06` | Both succeeded |
| Extension version constant | `2026110701`, unchanged since `0df9e5ec39`; `extension_version` distinguishes revisions |

Unknown ATTACH options pass through to `AdbcDatabaseSetOption`.

## Local environment

Redis Software 8.8.0, three shards, from `make -C go redis-up`. It used a
dedicated Compose project and ports. Setup exited 0 after its gate confirmed
effective 4x QPF (6 Search workers, mnp routing, 32 connections). The driver
came from `make -C go build` at this source. The client was macOS ARM64,
connecting over Docker's published localhost port, with Python 3.14.10,
DuckDB 2.0.1, PyArrow 26.0.1 and adbc-driver-manager 1.13.0.

## Results

| Check | Outcome |
|---|---|
| Scanner partition contract, emulated in a scratch script (not committed); run immediately after ingesting 2,000 rows with NULL strings and `DECIMAL(18,2)` | Seven generated shapes passed: `SELECT *`, a reordered projection, `"id" = ?`, `("id" >= ? AND "id" <= ?)`, `IS NULL`, `= ? AND IS NOT NULL`, and `IN (?, ?, ?)`. Each returned 8 partitions, read concurrently on separate connections from one database. Rows matched serial `ExecuteQuery` exactly, and partition schemas matched, including metadata |
| `scan_threads=16` as a database option | `NOT_IMPLEMENTED: Unknown database option 'scan_threads'` |
| `python3 -m unittest discover -s scripts -p 'test_ci_*.py'` | 24 tests OK |
| `benchmarks/olap-release`: `python3 -m unittest test_isolation` | 34 tests OK, 1 skipped (pre-existing skip) |
| New DuckDB test expectations, checked with plain DuckDB 2.0.1 on identical data | Matched |
| `pytest python/tests/test_duckdb.py` without `RUN_DUCKDB_TESTS` | Collected; 1 skipped by design |
| actionlint 1.7.7 on `test.yml` | Two SC2155 warnings, both also present on the base file; no new findings |
| `prepare_docs.py`, `mkdocs build --strict`, `check_docs.py` | 45 pages verified; new anchors and cross-page anchors present |

## Not verified here

- The DuckDB integration test with `ec1f2c2c06`, or with any scanner build.
  The client has no `cmake`, and managed network policy blocks
  `duckdb-extensions.query.farm`, `downloads.apache.org`,
  `files.pythonhosted.org` and GitHub release assets. CI's integrations job is
  the first end-to-end run.
- The Linux CI build of the new pin. Its overlay downloads ADBC 25 from
  `downloads.apache.org`, with `archive.apache.org` as a fallback.
- The signed Query.Farm binary's revision. The publishing run succeeded, but
  no binary was downloaded.
- The DuckDB test checks exact results, not which path ran. A `NOT_IMPLEMENTED`
  fallback would also pass it. The driver-level emulation above shows these
  shapes partition.
- Flex, Cluster API, live and unmanaged tables, and restricted ACL users
  through DuckDB.
