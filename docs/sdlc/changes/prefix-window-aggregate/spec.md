# Specification

An explicit prefix ROWS frame without exclusions can compute SUM, AVG,
and COUNT directly in input order using the normal aggregate state.
For eligible SUM, prove each unscaled coefficient fits one signed unit.
Accumulate in a wide integer and preserve exact output scale and the
standard BIGINT overflow error.

Calls sharing the same partition and ordering can reuse the previous
frame bounds for identical offset-free boundaries. Expression offsets
are still evaluated by the original path. Reuse holds one pair of
bounds per group.

The independent controls are `REDIS_WINDOW_PREFIX_AGGREGATES`,
`REDIS_WINDOW_COMPACT_PREFIX_SUM`, and `REDIS_WINDOW_SHARED_FRAME`.
Each path reports its processed row count.

[Intent](intent.md) · [Verification plan](plan.md)
