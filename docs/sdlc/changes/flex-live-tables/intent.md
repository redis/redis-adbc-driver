# Intent

2026-12-09. Requested in a Claude Code session: "fix live mode working with flex v2 with search". On `main` `5349bccc`. See [spec](spec.md), [plan](plan.md) and [validation](validation.md).

## Problem

Flex mode (Flex v2 with Search on disk) refused [live HASH tables](../../../live-hash-tables.md) everywhere. It refused `adbc.redis.live_tables` at database Open and at connection SetOption, and refused registration, SQL and Arrow creation, evolution and `live_hash` partitions, each with `Flex mode does not support live HASH tables` (NotImplemented, SQLSTATE `0A000`). [#778](https://github.com/redis/redis-adbc-driver/issues/778), which tracks full Flex support, lists live HASH tables among these refusals.

Two Search on Flex limits stood in the way:
- The live index used PAYLOAD_FIELD and SORTABLE attributes, and Search on Flex refuses both in FT.CREATE.
- Live reads ask FT.SEARCH INKEYS for candidate membership. Search on Flex INKEYS can miss a HASH over 8 MiB ([#796](https://github.com/redis/redis-adbc-driver/issues/796)), so a live read would silently omit such a row.

## Desired outcome

- Live HASH tables work in Flex mode with the default mode's live contract: registration, SQL and Arrow creation, reads, writes, MERGE, TRUNCATE, evolution, live schemas, Arrow replacement and `live_hash` partitions.
- Live reads in Flex mode never omit a matching row because of the INKEYS limit.
- Default mode is unchanged.
- The live tests run in Flex mode on Software Flex with verified 4x QPF and still pass on Redis Software RAM. [Redis Flex](../../../redis-flex.md#live-hash-tables) and the pages that mentioned the refusal describe the support.

## Exclusions

- No change to live semantics: rows stay live, without source snapshots, and a bound shared read view still refuses live tables.
- Flex mode's other refusals stay: materialized views (also over live tables), ALTER TABLE, foreign indexes outside unmanaged mode.
- Redis Cloud Flex and multi-shard Flex databases are not covered.
