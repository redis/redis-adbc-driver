# Scalar subquery bounds on unmanaged keys

2026-12-29 · Baseline `a23f4bda` (merged #1251) · Requested by Albert Wong

An inclusive unmanaged key range may identify one exact key even when
an endpoint comes from a scalar subquery. Flex can hit the scan proof
limit when it tries to verify a native INKEYS miss on the resulting
query.

Use the existing point-read proof when the resolved endpoints agree.
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916) tracks
the native INKEYS misses.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
