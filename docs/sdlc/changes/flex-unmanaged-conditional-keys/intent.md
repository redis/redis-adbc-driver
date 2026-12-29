# Conditional key predicates on Flex

Baseline `022a9baec` (merged #1246) · Requested by Albert Wong

On a 4,099-document application index, bounded `CASE` and `COALESCE`
predicates return rows on RAM. On Flex, a wide HASH can miss native
INKEYS and exceed the 4,095-document scan proof limit.

Let Flex identify the exact keys that can satisfy a conditional
predicate and verify application-index membership before reading them.
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916) tracks the
native INKEYS misses.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
