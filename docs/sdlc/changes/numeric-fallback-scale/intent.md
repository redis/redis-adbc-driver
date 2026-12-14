# Intent

Requested 2026-12-04 by the repository owner, through the session that
validated [#832](https://github.com/redis/redis-adbc-driver/pull/832) (#823,
#824): fix value-dependent `NUMERIC` values that come back mis-scaled where the
driver writes them into the declared fallback Arrow type. Base: main
`240be678` (after #832 merged). No GitHub issue was filed; the problem is
recorded in the [#823/#824 validation](../numeric-result-types-823-824/validation.md#limitations).
See [spec](spec.md), [plan](plan.md), [validation](validation.md).

## Problem

An unconstrained `NUMERIC` expression (a division involving `NUMERIC`,
`EXTRACT`, a variance, or arithmetic over them) has values of differing
scales. `Coerce` to an unconstrained `NUMERIC` keeps each value's scale. A
top-level `ExecuteQuery` column gets a precision and scale from its values
(`resolveNumericColumns`) and each value is then coerced to it, so it is exact.
Nested fields and live partition columns instead keep the declared fallback
Arrow type `decimal256(76,16)`, and `appendValue` wrote each value's
coefficient unchanged into that scale-16 builder. With `v BIGINT` = 2^62:

- `ExecutePartitions` + `ReadPartition` of `SELECT v / 3.0` returned
  1537.2286728091293013 instead of 1537228672809129301.3.
- `ARRAY[v / 3.0]`, `ROW(v / 3.0)` and `array_agg(v / 3.0)` returned the same
  mis-scaled element; `ARRAY[v / 3.0, 1.0 / 4]`, whose elements the array
  constructor puts at scale 20, returned 15372286728091293013000 and 2500.

Values that don't fit the fallback (more than 16 nonzero fractional digits,
more than 60 integer digits) came back as other numbers, and a coefficient
above 255 bits would make Arrow's `FromBigInt` panic. The defect is present in
v0.0.32.

## Outcome wanted

- Every value written into an Arrow decimal is at that decimal's scale:
  exact, or an error naming the value and suggesting a `CAST`. Never silently
  rounded or truncated.
- Focused integration tests for the partition, `ARRAY` and `ROW` cases, with
  exact values, that fail on main and are kept.

## Scope and exclusions

- Arrow conversion only. Declared types, `ExecuteSchema`, partition
  descriptors, storage, Search pushdown and arithmetic are unchanged.
- Nested fields and live partitions keep the fallback type; they are not
  resolved from values (see [spec](spec.md#alternatives)).
- Retained partitions already take the type from the values, since they run
  the statement before returning the schema; they are a control here.
- No PostgreSQL compatibility claim beyond the existing contract.
