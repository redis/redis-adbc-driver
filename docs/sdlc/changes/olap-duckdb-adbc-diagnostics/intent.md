# Intent

Requested 2026-12-02 (UTC) by the user ("work on #770"). Base: main `0bb7754c`. Issue: [#770](https://github.com/redis/redis-adbc-driver/issues/770). See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Problem:
- **The third engine records why it has no diagnostics.** The OLAP harness's `duckdb_adbc` route records `duckdb_adbc_execution_diagnostics_unavailable` instead of driver diagnostics, because the driver could not record them for DuckDB's attached catalog.
- **That limit is gone.** #768 made the diagnostics option a database and connection option, naming a directory with one file per execution. #769 records partition planning and each partition read, the path DuckDB uses for the harness's `READ_ONLY` attachment.
- **The harness doesn't use it yet.** It never sets the option for this route, so DuckDB-route problems such as #627 still have no rows read or Redis time per partition in their records.

Outcome wanted, from #770:
- Pass a private per-query directory in `ATTACH`.
- Keep the warm-up and the timed runs apart.
- Record a sanitized summary per run and keep the raw files private, moving them to `failed-artifacts/` after a failed validation.
- Keep older drivers working.

Decision:
- **Opt-in, not always on.** #770 proposed always on, but the harness's [query-diagnostics spec](../olap-query-diagnostics/spec.md) keeps timed runs uninstrumented so they stay comparable with earlier records. The direct route instruments only its warm-up.
- **Why the warm-up alone isn't possible here.** An ATTACH option lasts for the whole attachment, so it can't be limited to the warm-up. Re-attaching for the timed runs would change what they measure: a fresh attachment, connection setup and the Flex probe.
- **So:** a strict boolean profile setting, `duckdb_adbc_execution_diagnostics`, off by default. When on, the record's `scope` says the timed runs were sampled. When off, the record says why there is nothing.

Scope: harness and documentation. No driver change. The direct route is unchanged.
