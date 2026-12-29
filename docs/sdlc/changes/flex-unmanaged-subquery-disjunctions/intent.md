# Explicit Flex lookups for disjunctive subqueries

Baseline `0634834d` (merged #1234) · Requested by Albert Wong

Correlated EXISTS and positive IN subqueries under OR can describe a finite
set of Redis HASH keys. The unmanaged Flex planner previously scanned the
index for these SQL shapes and could fail at the scan proof limit.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
The native INKEYS miss is tracked in
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916).
