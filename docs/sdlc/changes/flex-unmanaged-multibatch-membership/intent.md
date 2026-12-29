# Batching explicit unmanaged key lookups on Flex

Baseline `3a2347619` (merged #1240) · Requested by Albert Wong

A SQL IN or ANY predicate can identify a finite set of keys that exceeds
one 128-command membership pipeline. Flex fell back to the source scan,
which could fail at its smaller proof limit even though RAM completed
the same statement.

Keep explicit key requests bounded while permitting more than one native
batch. [MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916) tracks
the native INKEYS miss.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
