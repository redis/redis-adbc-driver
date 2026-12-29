# Quantified array key predicates on Flex

2026-12-29 · Baseline `5e4b3d5f` (merged #1247) · Requested by Albert Wong

SQL predicates such as `__key = ALL(ARRAY['key'])` and negated array
inequality can restrict a query to exact keys. The Flex scan path can
hit its 4,095-document membership proof limit when native INKEYS
misses a wide indexed HASH.

Use the existing Flex point-read proof whenever the array bounds the
possible keys. [MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916)
tracks the native INKEYS misses.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
