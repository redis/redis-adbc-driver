# Preserve wide live SQL writes on Flex

2026-12-28 · Baseline `00056f08` · Requested by Albert Wong

A 25 MiB live SQL INSERT succeeds on RAM and is refused by the Flex
driver's Redis Function argument guard. A 62 MiB live SQL UPDATE passes on
RAM and can be refused by Lua on a 256 MiB Flex database. Both operations
can write one application HASH with a native HSET.

See the [specification](spec.md), [plan](plan.md), and
[MOD-22441](https://redislabs.atlassian.net/browse/MOD-22441).
