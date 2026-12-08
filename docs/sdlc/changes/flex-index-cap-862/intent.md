# Intent

2026-12-07. Requested by the user in a Claude Code session: "work on github issues 758+". This record covers [#862](https://github.com/redis/redis-adbc-driver/issues/862), based on `main` `4a641e2f`. See [spec](spec.md), [plan](plan.md) and [validation](validation.md).

## Problem

Search on Flex (Redis Software 8.2.6-58, Search 8.8.8) admits a disk index only while (indexes + 1) × 3 MiB fits in 60% of the database's RAM; empty indexes count. A one-shard database with 256 MiB of RAM holds 51. The issue's Flex run of the `REDIS_URI` suite found two driver-side problems.

1. **Indexes pile up to the cap.** Every publication, DML segment, compaction output and eligible Arrow append creates an index, and retired ones stay registered until a maintenance worker reclaims them: one data prefix per step, one step per idle second, and nothing at `Close`. Short-lived connections leave their retired indexes behind, so the suite reached 51 and 45 tests failed with `SEARCH_DISK_CREATION`.
   - Those failures were I/O errors such as `failed to index final snapshot rows`, which don't say what to do.
   - At the cap the connection itself breaks. `adbc.redis.flex=auto`'s probe gets `SEARCH_DISK_CREATION` instead of its SORTABLE refusal, decides nothing, and gives default mode, which refuses every Flex table. `adbc.redis.flex=true`'s capability probe gets the same refusal and the connection fails to open. So no driver connection can drop a table to free a slot.
2. **Wide indexes hang the shard.** Each integer column of a Flex plain index is NUMERIC plus a TAG key mirror (#677), so a 64-column table has 129 attributes per index. HSET cost rises about tenfold between 98 and 108 attributes, and about nine such indexes hang the shard until node_wd restarts it (`TestSQLWideHashFetchBothAPIs` does this alone).

## Desired outcome

- At the cap, detection still selects Flex mode, an explicit Flex connection still opens, and that connection can read and drop tables.
- A statement whose index is refused this way fails with a resource error (SQLSTATE 53000) that names the cause, the `FT._LIST` count and the remedies, instead of an I/O error.
- Retired indexes are reclaimed as fast as they appear while a connection is open, and a closing connection reclaims briefly before it stops.
- New Flex plain indexes stay within a 90-attribute budget: TAG key mirrors are added only while there is room.
- The docs say all of this, including the cap's arithmetic.

## Exclusions

- No retry of a refused `FT.CREATE` after a reclaim pass. The issue asks whether final indexing may wait for reclamation; CLAUDE.md keeps row and index GC out of the snapshot admission path, so that stays a decision for the maintainers (see [spec](spec.md#open-questions)).
- No change to published indexes (Flex has no `FT.ALTER`), the storage protocol, ownership, writer fences or pins.
- No automatic `NOINDEX` and no warning for tables that pass the budget without mirrors; the docs recommend `NOINDEX`.
- No new suite-harness index ceiling: the reclamation changes are measured instead (see [validation](validation.md)).
- The server-side cap and hang are reported upstream separately.
