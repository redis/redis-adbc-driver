# Singleton unmanaged key ranges on Flex

Baseline `fb5f28af6` (merged #1242) · Requested by Albert Wong

Queries using equal endpoints in BETWEEN or inclusive key bounds can
identify one physical key. Flex previously scanned the unmanaged source
for these predicates and hit the scan proof limit on indexes where RAM
could return the row.

Use the existing exact-key membership path for these singleton ranges.
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916) tracks the
native INKEYS misses.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
