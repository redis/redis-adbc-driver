# Intent

Requested 2026-12-02 (UTC) by the user ("work on all bugs", the open `bug` issues). Base: main `0bb7754c`, rebased onto `208a7c63` (#770 changed `isolation.py` and the README; the three-way merge applied cleanly). Issue: [#754](https://github.com/redis/redis-adbc-driver/issues/754). See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Problem, in `benchmarks/olap-release/run.py`'s `metadata.json`:
- **`scale_factor` was always `1`.** The SF 0.1 Flex run of 2026-11-26 (`results/sf01-flex-a15b1e5c`) loaded SF 0.1 sources that had been placed under the `<suite>-sf1.duckdb` name.
- **`driver` was the wheel's version** (`importlib.metadata.version("adbc-driver-redis")`). Runs load a source build through `REDIS_ADBC_LIBRARY`, so `0.0.31` named a library that did not run. Only the DuckDB-over-ADBC route recorded the loaded library's SHA-256.

Outcome wanted, from #754:
- Record the real scale, checked against the source's row counts.
- For each Redis route, record the loaded library's file name and SHA-256 and the driver's own GetInfo version; keep the wheel's version as `driver_package`.
- Don't rewrite committed records.

Decisions:
- **An explicit `--scale-factor`, checked, rather than a scale inferred from counts.** TPC-DS row counts do not scale linearly above SF1, so inference would need the same table of counts and still guess between them. The check refuses a mismatch instead.
- **Committed records stay as they are.** The READMEs of `sf01-flex-a15b1e5c` and `sf1-flex-7c83c486` already give the real scale, build and library SHA-256 for every folder #754 lists, so no record or README needed a change.

Scope: harness, its tests and README. No driver change.
