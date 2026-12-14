# Spec

2026-12-04; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Contract

`appendValue` (`go/arrowconv.go`) writes a decimal at its builder's own Arrow
precision and scale (`arrowDecimal`):

- A value whose type has the builder's scale and a precision no larger than
  the builder's (every value `Coerce` converted to a `NUMERIC(p,s)` column)
  is appended unchanged, as before.
- Otherwise the coefficient is rescaled exactly: multiplied up to a larger
  scale, or divided down only when the dropped digits are zeros.
- A value that would lose a nonzero digit, or whose rescaled coefficient
  reaches 10^precision, fails with SQLSTATE `22003`
  (numeric_value_out_of_range, so `ADBC_STATUS_INVALID_DATA`). The message
  names the value and the Arrow type, explains the fallback (at most 60 integer
  and 16 fractional digits) when it is the fallback, and suggests a `CAST` to
  `NUMERIC(p,s)`.

All decimal writes to Arrow go through `appendValue` (`buildRecord`, streaming
scans and their typed appenders, records, lists, maps, unions, partition
readers and retained IPC writers), so they all get this check.

Where values meet the fallback `decimal256(76,16)`:

| Path | Type | After this change |
|---|---|---|
| Top-level `ExecuteQuery` column | from the values | unchanged (exact) |
| Retained partition column | from the values | unchanged (exact) |
| Nested field (`ARRAY`, `ROW`, `array_agg`) | fallback | exact, or `22003` |
| Live partition column | fallback | exact, or `22003` |
| Empty or all-NULL top-level result | fallback | unchanged (no values) |

`ExecuteSchema` already reports `list<decimal256(76,16)>` and similar for
nested fields, and the executed batches still use that type, so they agree.

**Cost.** The fast path is unchanged for constrained decimals. The rescale path
uses cached powers of ten for Arrow's 0–76 digits.

## Alternatives

1. **Resolve nested fields from their values**, as `resolveNumericColumns`
   does for top-level columns. Rejected here: query plans with such nested
   fields can stream (`streamable` checks only top-level columns), so the type
   would depend on whether a plan streams; `ExecuteSchema` would need to
   refuse nested value-dependent fields too (extending #824); and live
   partitions can't do it, since the schema precedes the rows.
2. **Round to scale 16**, as a `CAST(… AS NUMERIC(76,16))` would. Rejected:
   the request forbids rounding, and it would change values silently.
3. **Rescale exactly, else refuse.** Adopted. It needs no type or schema
   change, keeps `ExecuteSchema`, partitions and streaming consistent, and a
   `CAST` gives a type with room for the digits.

## Risks

- A query that returned mis-scaled values for a nested or live-partition
  element with more than 16 nonzero fractional digits (`ARRAY[1.0 / 3]`,
  `array_agg(a / b)` with small quotients) now fails. Its earlier values were
  wrong, so no correct result is lost; the error says how to cast.
