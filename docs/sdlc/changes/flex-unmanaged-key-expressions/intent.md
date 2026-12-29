# Compose explicit unmanaged key predicates on Flex

2026-12-28 · Baseline `10eac3b9` · Requested by Albert Wong

The [paired SQL runner](../../../../go/pgdiff/README.md) exposed six more
unmanaged queries that return rows on RAM and exceed Flex's scan membership
proof budget. Typed arrays, cast keys, grouped disjunctions and null-safe
equality can all describe a finite set of physical keys.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
The native INKEYS miss is tracked in
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916).
