# Exact unmanaged key expressions on Flex

Baseline `575231155` (merged #1239) · Requested by Albert Wong

SQL predicates that identify specific application-owned Redis HASH keys
can still fall into a Flex source scan. Once an unresolved INKEYS miss needs
a complete membership proof on an index with 4,096 or more documents,
the scan fails even for a query that identifies one key.

Use the existing exact-key membership path for the additional SQL forms
when their byte identity can be proved. [MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916)
tracks the native INKEYS miss.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
