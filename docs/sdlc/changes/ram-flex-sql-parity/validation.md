# Validation

2026-12-28 · Three-shard Redis Software RAM and Flex v2 with Search on disk,
Redis 8.8.0. Both fixtures verified active 4× QPF, six Search workers,
`mnp` routing, and 32 connections.

| SQL regression | Baseline RAM | Baseline Flex | Patched RAM and Flex |
| --- | --- | --- | --- |
| `SELECT n_live_tup FROM pg_stat_user_tables WHERE relname = 'it_stat_tmp'` after deleting a temporary-table row | 1 | 3 | 3, matching `COUNT(*)` |
| `SELECT n FROM redis_foreign.type_filter ORDER BY n` with a command-level TYPE denial injected at the transport | Included row `7` | Permission error | Included row `7`, with the filtered row excluded |
| Managed `INSERT` of UTF-8 text with a character spanning the 4,096-byte TAG boundary | Inserted | Index publication failed | Inserted, with exact equality and LIKE results |

The focused selection passed 17 top-level tests on each backend. It included
managed index rebuild, reads across old and new segments, DDL, unmanaged
partition membership, and incomplete or malformed Search proof handling.
An expanded parallel-append regression passed on both backends with the
unsafe value introduced by one writer and a clean value published by the
other. The Go unit suite, `go vet ./...`, and `git diff --check` passed.
`TestSQLTagLongValues` was removed from the Flex Go allowlist. The driver
workaround covers managed snapshots. Native TAG truncation in live and
application-owned indexes still depends on
[MOD-22185](https://redislabs.atlassian.net/browse/MOD-22185).

The full native ADBC suite passed 584 tests and three subtests on each
backend. Flex runs with 256 MiB, 512 MiB, and 2 GiB RAM tiers hit the Search
disk-index write-buffer budget. The successful run used a fresh three-shard
Flex fixture with a 4 GiB RAM tier and verified 4× QPF.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).
