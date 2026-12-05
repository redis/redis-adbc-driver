# Intent

Requested 2026-12-04 by the repository owner: fix [#823](https://github.com/redis/redis-adbc-driver/issues/823) and [#824](https://github.com/redis/redis-adbc-driver/issues/824), validating on an EC2 host, until both issues close. Base: main `46d50b0f`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

## Problem

Both issues come from the [Redis ADBC DuckDB extension](https://github.com/Redislabs-Solution-Architects/redis-adbc-duckdb), which binds a scan with `AdbcStatementExecuteSchema`, executes on a fresh connection, and fails when the stream's schema differs from the bound one. DuckDB imports Arrow decimals of at most 128 bits.

- **#823.** `SUM(bigint)` declares `NUMERIC(76,0)`, and `AVG` of integers and decimals `NUMERIC(76,max(16,s))`. Both are Arrow decimal256, although every value fits in 38 digits. DuckDB can't read `sum()` or `avg()` over BIGINT (Redislabs-Solution-Architects/redis-adbc-duckdb#17).
- **#824.** An unconstrained `NUMERIC` expression, such as a division, gets its Arrow precision and scale from its values when it runs (`resolveNumericColumns`). `ExecuteSchema` doesn't run the statement and reports the fallback `decimal256(76,16)`, which the executed batches don't use. The [Flight SQL server](https://github.com/redis/redis-apache-arrow-flight) forwards that schema in its `FlightInfo`, so a client that checks the stream against it fails too.

## Outcome wanted

- `SUM(bigint)` and `AVG` declare the precision their values can reach, with the same values and scales, so that they are decimal128 when 38 digits suffice. `ExecuteSchema`, `GetTableSchema` of tables created from them, and the batches agree.
- `ExecuteSchema` never reports a type that the executed batches don't use for a value-dependent column.
- Regression tests that fail on main, kept with the fix.

## Scope and exclusions

- SQL result typing only. No change to storage formats, Search pushdown or the exact-sum arithmetic. Values, scales and the PostgreSQL meaning (a NUMERIC result) stay as they are.
- Unconstrained `NUMERIC` results keep their value-dependent execution types: a fixed static type would either round values with more than 16 decimal places or be much wider than the values (see [spec](spec.md#824-alternatives)).
- `GetTableSchema` of a view with a value-dependent column still reports the fallback: the catalog can't refuse to describe a view.
- No PostgreSQL compatibility claim beyond the existing contract.
