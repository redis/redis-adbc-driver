# Ordered row key ranges on Flex

Baseline `189aed3e1` (merged #1245) · Requested by Albert Wong

An ordered range on a SQL row can identify one unmanaged physical key
when the lower and upper endpoints begin with the same `__key`. Flex
previously scanned in this case and could hit its smaller membership
proof limit.

Reuse the exact-key membership path for that boundary key.
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916) tracks the
native INKEYS misses.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
