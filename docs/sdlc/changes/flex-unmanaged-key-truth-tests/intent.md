# Boolean tests on unmanaged key predicates

2026-12-29 · Baseline `3682141d` (merged #1248) · Requested by Albert Wong

Boolean wrappers can preserve a predicate's exact unmanaged key
constraint. Without that proof Flex can scan and hit the
4,095-document proof limit when native INKEYS misses an indexed HASH.

Let those SQL predicates use the existing point-read membership
path whenever their Boolean and NULL behavior allows it.
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916) tracks the
native INKEYS misses.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
