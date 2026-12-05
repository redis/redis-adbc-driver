# Spec

2026-12-04; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## #823: declared SUM and AVG precision

`funcType` (`go/eval.go`) declares:

| Call | Before | After | Arrow |
|---|---|---|---|
| `SUM(SMALLINT)`, `SUM(INTEGER)` | `BIGINT` | unchanged | int64 |
| `SUM(BIGINT)` | `NUMERIC(76,0)` | `NUMERIC(38,0)` | decimal128 |
| `SUM(NUMERIC(p,s))` | `NUMERIC(min(76, max(38, p+19)), s)` | unchanged | decimal128 when p ≤ 19 |
| `AVG(SMALLINT / INTEGER / BIGINT)` | `NUMERIC(76,16)` | `NUMERIC(21,16)`, `(26,16)`, `(35,16)` | decimal128 |
| `AVG(NUMERIC(p,s))` | `NUMERIC(76, S)` | `NUMERIC(min(76, max(1, p − s + S)), S)` | decimal128 when p − s + S ≤ 38 |
| `SUM`, `AVG` of an unconstrained `NUMERIC` | `NUMERIC`, `NUMERIC(76,16)` | unchanged | decimal256 |

where S = max(16, s), the scale `exactSum.meanValue` already rounds to.

**Bounds.**
- A sum of fewer than 2^63 int64 values is below 2^63 · 2^63 = 2^126 < 10^38 in magnitude. This is the row-count bound the decimal rule already uses (19 coefficient digits for the count).
- A mean is never larger in magnitude than the largest input. That input is representable at scale S ≥ s, and rounding to the nearest multiple of 10^−S is monotone, so the rounded mean can't pass it either. The mean therefore needs at most the input's integer digits: 5, 10 or 19 for the integer types, p − s for `NUMERIC(p,s)` (negative when s > p, as in `NUMERIC(3,5)`; at least one digit is declared).

Values, scales and NULL handling are unchanged. All execution paths (driver accumulators, window frames, Search and server reducers, partitioned and parallel merges, Flex star joins) already build their values from the plan's declared type, so `ExecuteSchema`, `CREATE TABLE … AS`, views and batches pick up the narrower type together.

**Compatibility.** These results change from Arrow decimal256 to decimal128 (or to a narrower decimal256 for `AVG` of wide decimals). Tables created earlier with `CREATE TABLE … AS` keep their stored types. Views created earlier keep their stored column types, which `GetTableSchema`, `GetObjects` and `information_schema.columns` report from `viewMeta.Columns`; queries over them re-plan the body (`viewRelation`) and use the narrower types, and `CREATE OR REPLACE VIEW` stores them. The [PostgreSQL 18 record](../postgresql18-359/validation.md) described the earlier precision as an Arrow contract, not PostgreSQL semantics, which leave NUMERIC precision unbounded; it stays as a historical record. #823 offered an opt-in option if the wider default had to stay. Nothing documents a dependency on precision 76, and the narrower type holds every value, so this changes the default instead.

## #824: ExecuteSchema and value-dependent NUMERIC

A top-level result column of unconstrained `NUMERIC` type (`ColType{Kind: KindDecimal, Precision: 0}`) is value-dependent: `fitResult` gives it the precision and scale of the returned values, and only a result with no decimal values keeps the declared fallback `decimal256(76,16)`. Such columns come from divisions involving `NUMERIC`, `EXTRACT`, the variances and standard deviations of integers and decimals, and expressions over them.

`ExecuteSchema` (`go/statement.go`) plans the statement as before. Then, if a result column is value-dependent and the statement can return rows, it fails with `ADBC_STATUS_NOT_IMPLEMENTED`, SQLSTATE `0A000` (feature_not_supported), naming the column and suggesting `CAST(… AS NUMERIC(p,s))`.

A statement can't return rows, which planning alone shows (`executor.returnsNoRows`), when:
- the plan has `noRows`: `LIMIT 0`, `FETCH FIRST 0 ROWS ONLY`, or a `HAVING` or `QUALIFY` that is never true; or
- its `WHERE` is never true (`neverTrue`, [empty.go](../../../../go/empty.go)), and it is not a set operation, has no grouping sets or `HAVING`, and is not an aggregate without `GROUP BY`, which returns one row from no input rows.

Such a statement executes with the fallback, so `ExecuteSchema` reports it exactly. This keeps dbt's column queries (`select * from (…) as __dbt_sbq where false limit 0`) working through `ExecuteSchema`. DML with `RETURNING` and `SHOW` are never treated as empty.

**Consumers.**
- The Flight SQL server already treats `NOT_IMPLEMENTED` from `ExecuteSchema` as "omit the schema from `FlightInfo`; the client reads it from the stream" (`infoSchema` in redis-apache-arrow-flight `server/sqlserver.go`), which is now correct for these queries.
- The DuckDB extension surfaces the driver's error at bind, which names the column and the cast, instead of its own decimal256 refusal.
- Callers that read only column names from `ExecuteSchema` for such statements now get an error. They can execute the statement or cast.

**Unchanged.** Execution types, streaming rules, the empty-result fallback, partition descriptors, Substrait (whose plans carry explicit decimal types), nested value-dependent fields (only top-level columns are resolved from values), and `GetTableSchema` for views.

## #824 alternatives

The issue listed three options:
1. **Execute with the declared type.** Casting to `decimal256(76,16)` rounds values with more than 16 decimal places, such as `1.0 / 30000000`, and makes every such result decimal256. Rejected: it changes values.
2. **Infer a static precision and scale.** A division's PostgreSQL scale depends on the operands' magnitudes (`select_div_scale`). The static bound for `NUMERIC(15,2) / NUMERIC(15,2)` is about `NUMERIC(51,36)`, and for `CAST(v AS NUMERIC) / 3` (bare `NUMERIC` is `NUMERIC(38,9)` here) about `NUMERIC(69,40)`, where the values need `decimal128(28,9)`. Rejected: much wider than the values, so DuckDB still couldn't read them.
3. **Refuse `ExecuteSchema` when the type depends on the values.** Adopted, except for statements that can't return rows, which execute with the fallback.
