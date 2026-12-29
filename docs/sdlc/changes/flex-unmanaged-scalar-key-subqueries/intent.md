# Scalar subqueries that supply unmanaged keys

2026-12-29 · Baseline `09dcffa0` (merged #1250) · Requested by Albert Wong

An equality or null-safe equality predicate can obtain an exact
unmanaged key from a scalar subquery or from one field in a row
comparison. When the predicate has no explicit key proof, a native
INKEYS miss can hit the Flex scan proof limit.

Reuse the existing bounded subquery and exact-key membership paths.
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916) tracks
the native INKEYS misses.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
