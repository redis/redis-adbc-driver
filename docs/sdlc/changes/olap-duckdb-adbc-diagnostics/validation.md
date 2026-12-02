# Validation

2026-12-02 (UTC). Harness: this change on main `0bb7754c`. See [intent](intent.md), [spec](spec.md), [plan](plan.md). Issue: [#770](https://github.com/redis/redis-adbc-driver/issues/770).

**Result.** With `duckdb_adbc_execution_diagnostics` on, a real `--include-duckdb-adbc` run of TPC-DS SF1 Q90 on the Software Flex fixture recorded per-run driver diagnostics for the DuckDB-over-ADBC route. Every run's processed rows equal the rows of the tables the query scans. Off, nothing changes. The synthetic tests failed on main and pass.

## Failing first (main `0bb7754c`)

`python3 -m unittest test_diagnostics.DuckdbAdbcDiagnosticsTests test_diagnostics.WorkerDiagnosticsTests` (Python 3.15.2): 10 tests, 3 failures and 4 errors.
- **Missing pieces:** `diagnostics.DUCKDB_ADBC_DIRECTORY`, `diagnostics.summarize_run` and `isolation.duckdb_adbc_execution_diagnostics` did not exist.
- **Opted in:** no `duckdb_adbc_execution_diagnostics` field.
- **An older driver:** one `ATTACH` instead of a retry.
- **Off by default:** the old reason, without the opt-in.

## After the fix

- `python3 -m unittest test_diagnostics`: 30 tests, OK.
- The CI command, `python3 -m unittest discover -s benchmarks/olap-release -p 'test_*.py'`: 117 tests, OK, 1 skipped. The skip is the privileged cgroup test, which CI runs separately.
- These ran on Python 3.15.2 locally. CI uses 3.14.

## Live run on the Software Flex fixture

**Setup.**
- **Server:** Redis Software 8.2.6-58 Flex: Redis 8.8.0, 1 shard, 64 GiB with an 8 GiB RAM tier, verified 4x QPF, with TPC-DS SF1 loaded and gated.
- **Client:** `adbc-olap-release-client:20261123` in the server's network namespace, with this branch's harness. DuckDB 2.0.1, and `adbc_scanner` `ec1f2c2c06` installed by the harness from the signed Query.Farm repository, with the user's approval.
- **Driver:** a Linux ARM64 library with #768 and #769, the same driver as main `0bb7754c`. SHA-256 `7bd3d1d88c0676c152e72d38e8487ac787cefc6f64be4dbcc844e42a89cf3535`.
- **Profile:** the fixture's private profile, with `"duckdb_adbc_execution_diagnostics": true` added through a mounted copy of `connection.json`.
- **Command:** `run.py tpcds --reuse-loaded --query 90 --include-duckdb-adbc`.

**Results.**
- **Engines:** `duckdb`, `redis` and `duckdb_adbc` were all `ok`. `duckdb_adbc` timed 8.23, 9.45 and 9.71 s. Those runs were sampled and are on macOS Docker Desktop, so they are not performance evidence.
- **Scope:** `duckdb_adbc_execution_diagnostics.scope` was `warm-up and timed runs`, with 4 runs (`repeat` 0–3).

| Run | Files | Statuses | Partition reads | Processed rows | Redis commands |
| --- | --- | --- | --- | --- | --- |
| 0 (warm-up) | 72 | 8 `execute_returned`, 64 `stream_closed` | 64 | 1,626,088 | 1,633,841 |
| 1 | 72 | the same | 64 | 1,626,088 | 1,633,825 |
| 2 | 72 | the same | 64 | 1,626,088 | 1,633,825 |
| 3 | 72 | the same | 64 | 1,626,088 | 1,633,825 |

**Reading the table.**
- **Files:** Q90 reads four tables in each of its two subqueries. That makes 8 scans, each with one planning file and 8 partition reads.
- **Rows:** 1,626,088 is exactly twice `web_sales` (719,384) + `household_demographics` (7,200) + `time_dim` (86,400) + `web_page` (60). DuckDB applies the filters itself, because `query_pushdown` is false.
- **Privacy:** the record held only these counts and sums. No per-query folder remained afterwards, and nothing was retained, since validation passed.

## Not covered

- **A failed validation's retention** is covered by the synthetic test only; it was not run live.
- **An older driver's `ATTACH` refusal** is covered by the synthetic test only. The live refusal message itself was observed on 2026-12-02 with main `a3ed3db0`'s driver ([#756 validation](../issue-756-diagnostics-option/validation.md)).
