# Negated and quantified key subqueries on Flex

2026-12-29 · Baseline `15e96a7c` (merged #1249) · Requested by Albert Wong

Negated NOT IN and scalar equality ALL can constrain a SQL query to
exact unmanaged keys. The Flex scan path can hit its 4,095-document
membership proof limit when native INKEYS misses a wide indexed HASH.

Reuse the bounded subquery and point-read paths when a predicate
establishes the exact keys. [MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916)
tracks the native INKEYS misses.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
