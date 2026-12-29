# Exact keys in SQL text concatenation

2026-12-29 · Baseline `3ae0bae3` (merged #1252) · Requested by Albert Wong

Queries can compare an unmanaged physical key with fixed text before
or after it. These comparisons can identify one byte-exact key, but
on Flex the ordinary scan can hit the proof limit when native INKEYS
misses a wide indexed HASH.

Recover the exact physical key from the comparison and use the
existing point-read membership proof.
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916) tracks the
native INKEYS misses.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
