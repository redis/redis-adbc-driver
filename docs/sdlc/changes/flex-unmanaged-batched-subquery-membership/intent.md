# Batched subquery key lookups on Flex

Baseline `7201df99f` (merged #1241) · Requested by Albert Wong

Literal IN lists and ANY arrays can span several exact-key membership
batches. The same set from SQL subqueries still fell back to the smaller
source-scan proof on Flex.

Reuse bounded point membership when a subquery supplies an exact set
of physical keys. [MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916)
tracks the native INKEYS miss.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
