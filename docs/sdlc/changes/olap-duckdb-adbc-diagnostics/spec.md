# Spec

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md). Amends the DuckDB part of [`olap-query-diagnostics`](../olap-query-diagnostics/spec.md). User-facing description: the [harness README](../../../../benchmarks/olap-release/README.md#per-query-diagnostics).

**Profile.**
- `connection.json` `duckdb_adbc_execution_diagnostics`: `true` or `false`, absent meaning `false`. Any other value is a `ValueError` (`duckdb_adbc_execution_diagnostics`).
- It is checked in `connect_engine` before DuckDB opens.

**ATTACH** (`connect_engine`, `duckdb_adbc`):
- When on, the options include `adbc.redis.execution_diagnostics_file` = `<per-query folder>/duckdb_adbc-diagnostics`.
- **An older driver.** If `ATTACH` fails with an error naming that option, the worker attaches again without it and keeps the redacted message, at most 200 characters, for the record. Any other `ATTACH` error fails as before.
- When off, `ATTACH` is unchanged.

**Per run** (`engine_worker`):
- After each run's execute and fetch, after its time was taken, `diagnostics.collect_run(directory, repeat)` moves the directory's `*.execution.json` files into `run-<repeat>/` and summarizes them (`diagnostics.summarize_run`).
- The worker status gets `duckdb_adbc_execution_diagnostics` = `{"scope": "warm-up and timed runs", "runs": [{"repeat": n, ...summary}]}`.
- A run that fails or times out records the files it left, under its `repeat`, as the worker exits.

**Summary** (`summarize_run`). Each run entry carries only counts and sums:
- `files`;
- `statuses`: counts by the driver's statuses (`running`, `execute_returned`, `execute_failed`, `stream_closed`, `stream_failed`), with `other` for any other value and `unreadable` for a file that is not a JSON object;
- `partition_reads`: the `stream_*` files;
- sums of `processed_rows`, `matched_rows`, `redis_commands`, `redis_round_trip_worker_seconds`, `socket_read_worker_seconds`, `connection_read_bytes` and `connection_written_bytes`;
- `max_execute_elapsed_seconds`.

No plan, phase, name, query or value is recorded. Non-finite and non-numeric values are ignored.

**Record** (`run_query`). Worker status keys reach the record as before. Without `duckdb_adbc_execution_diagnostics`, the record carries `duckdb_adbc_execution_diagnostics_unavailable`, saying one of:
- off by default (`DUCKDB_ADBC_UNAVAILABLE`, which names the opt-in);
- `rejected by the driver at ATTACH: <message>`;
- opted in, but the worker returned no diagnostics.

**Privacy and retention.**
- The raw files stay in the private per-query folder (mode 0700) and are removed with it.
- After a failed validation, `retain_artifacts` also moves `duckdb_adbc-diagnostics/` into `failed-artifacts/`.

**Unchanged:** the direct route's warm-up-only sidecar, all timings, statuses and validation, and the `diagnostics.sanitize` whitelist. `diagnostics.STATUSES` now includes the partition-read statuses.
