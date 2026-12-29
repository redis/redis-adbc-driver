# Literal row comparisons on unmanaged Flex sources

Baseline `cd9602861` (merged #1244) · Requested by Albert Wong

A literal tuple IN list or row comparison can constrain the first item
to an exact physical key. Flex still scanned for these forms, even
after row-valued subqueries gained exact-key discovery in #1244.

Use the leading byte-exact comparison to select candidates. Keep the
full SQL row predicate and application-index membership proof.
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916) tracks the
native INKEYS misses.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
