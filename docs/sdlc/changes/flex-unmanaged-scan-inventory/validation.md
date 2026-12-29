# Validation

Compared with merged #1254 on Redis Software 8.8.0 with verified active
4× QPF. The broad Flex fixture used three shards and 4 GiB of RAM.
The 256 MiB Flex fixture used one shard in a 1 GiB database.

The standalone baseline reproduced 10 scan differences on a
4,099-document application index with two indexed 9 MiB HASHes and
one FILTER-excluded HASH. The probes include unbounded counts,
numeric and key ranges, a wildcard, a key expression, disjunction,
DISTINCT, grouping, sorted LIMIT, and a derived query.

The complete 256 MiB comparison improved from **341/351** to
**351/351**. It fixed all 10 differences with no regressions, RAM
result changes, or infrastructure errors.

The broad sweep improved from **996/1,006** to **1,006/1,006**,
including 153 cases with matching SQL errors. It fixed the same 10
differences with no regressions, RAM result changes, or infrastructure
errors. Go unit tests, Go vet, 49 pgdiff unit tests, and focused Redis
Software Go tests passed.

A fresh 16-case sweep with 4,096, 8,195, and 16,003 indexed documents
matched RAM on both Flex fixtures. It covered wildcard and key-range
filters, transformed keys, boolean combinations, DISTINCT, a join,
window functions, and grouped HAVING queries.

On 256 MiB Flex, native INKEYS still omitted both indexed 9 MiB HASHes.
Match-all FT.SEARCH listed both on RAM and Flex. The native
FT.AGGREGATE pipeline with LOAD @__key returned 4,097 documents on
Flex and 4,099 on RAM. The scan inventory uses FT.SEARCH.
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916),
[MOD-22480](https://redislabs.atlassian.net/browse/MOD-22480)

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).
