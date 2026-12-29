# Unmanaged row membership on Flex

Baseline `8f2c68684` (merged #1243) · Requested by Albert Wong

A row-valued IN or equality ANY subquery can identify exact Redis keys
alongside other SQL columns. Flex previously scanned the unmanaged source
for these predicates and hit the scan proof limit on an index that RAM
could query successfully.

Use the key field for candidate discovery and preserve the complete SQL
tuple comparison. [MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916)
tracks the native INKEYS misses.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
