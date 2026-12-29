# Validation

Compared merged #1239 (`575231155`) with the fix on Redis Software 8.8.0
with verified active 4× QPF. The broad sweep used three shards on each
backend and 4 GiB RAM on Flex. The targeted Flex fixture used one shard
and 256 MiB RAM within a 1 GiB database.

The six repros use the same 4,099-document application index on both
backends. The source includes a 9 MiB HASH and an existing HASH excluded
by the application's Search FILTER. Merged #1239 returned the rows below
on RAM. Every repro hit the 4,095-document scan proof limit on Flex.
With the fix, both backends return these rows.

| SQL predicate | Values of `n` |
| --- | --- |
| Equality on a TEXT cast of `__key` | 9001 |
| IN on an unbounded VARCHAR cast of `__key`, including the excluded key | 9001 |
| LIKE with a literal key and escaped schema underscore | 9001 |
| LIKE with an escaped key underscore under OR | 9001, 9002 |
| IS TRUE around a bounded key guard with a residual filter | 9001 |
| Negated distinctness and inequality, including the excluded key | 9001 |

The broad sweep improved from **718/724** to **724/724**, including 151
matching SQL-error cases. The 256 MiB unmanaged sweep improved from
**36/42** to **42/42**. Neither sweep found changed RAM outcomes,
regressions, or infrastructure errors.

Go unit tests, `go vet ./...`, and 49 pgdiff unit tests passed. Focused
membership and CHAR comparison tests ran on both backends. The planner
tests check that length-limited casts, wildcard or case-folded patterns,
and ambiguous UTF-8 stay outside the exact-key path.

The point-read path still requires a complete application-index proof of
at most **16,383 documents**. A direct INKEYS control on the 9 MiB HASH
returned one on RAM and still returned zero on 256 MiB Flex
([MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916)).

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).
