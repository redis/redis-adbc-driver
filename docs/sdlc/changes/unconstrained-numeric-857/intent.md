# Intent

Requested 2026-12-04 by the repository owner: work on
[#857](https://github.com/redis/redis-adbc-driver/issues/857). Base: main
`c50b50a8`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

## Problem

Since [#832](https://github.com/redis/redis-adbc-driver/pull/832) (v0.0.33),
`ExecuteSchema` refuses a top-level result column of unconstrained `NUMERIC`
type, whose Arrow precision and scale execution takes from the values
(`ADBC_STATUS_NOT_IMPLEMENTED`, SQLSTATE `0A000`). The refusal is accurate, but
a consumer that must know the column types before it executes, such as the
[Redis ADBC DuckDB extension](https://github.com/Redislabs-Solution-Architects/redis-adbc-duckdb)'s
`redis_adbc_scan`, then needs a hand-written `CAST(… AS NUMERIC(p,s))` in every
place such a column appears: a decimal column divided by 3, `EXTRACT`, a
variance, or `SUM`, `MIN`, `MAX` and `ABS` over them. Such results also
materialize before their schema is published, where the cast would let them
stream.

## Outcome wanted

- An opt-in database and connection option, `adbc.redis.unconstrained_numeric`,
  naming a `NUMERIC(p,s)` type. Unset, which is the default, changes nothing.
- When it is set, each top-level unconstrained `NUMERIC` result column behaves
  as if the statement cast it to that type: values round to scale `s` as `CAST`
  rounds, a value needing more than `p` digits fails with SQLSTATE `22003`, and
  `ExecuteSchema`, the batches, empty results and partitions all use the type.
  Such queries can stream where a hand-written cast lets them.
- Columns with a declared `NUMERIC(p,s)` and explicit casts are unaffected.
- The DuckDB extension can then set `NUMERIC(38,16)` by default
  ([redis-adbc-duckdb#16](https://github.com/Redislabs-Solution-Architects/redis-adbc-duckdb/issues/16#issuecomment-7431948552)).
  The issue's follow-up comment asks for coverage of that exact value.

## Scope and exclusions

- Result types and values only. Storage, stored table and view definitions,
  `CREATE TABLE … AS`, `INSERT … SELECT`, materialized views and Search
  pushdown are unchanged; the option shapes what a connection returns.
- Nested fields (`ARRAY`, `ROW`, `array_agg` elements) keep the exact
  `decimal256(76,16)` fallback from #844. The issue leaves this as an open
  question; it is recorded for the owner's decision, not changed here.
- The driver's own default stays unset: #832's reasons against a static default
  type (rounding or excess width) still hold. A caller that sets the option
  accepts the rounding and overflow behavior a cast gives it.
- No PostgreSQL compatibility claim beyond the existing contract.
