# Flex INKEYS misses above the native Search result limit

On 2026-12-30, the maintainer requested a reproduction and a membership-safe
fix from merged PR #1256 (`0095748a`). That PR removed the driver's fixed
ceiling. A Search result limit can still refuse the complete match-all request
on application-owned indexes. The native miss is tracked in
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916).

See the [contract](spec.md), [plan](plan.md), and [validation](validation.md).
