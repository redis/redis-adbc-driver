# Intent

2026-12-03; base: `main` (`d6410842`). Follows
[#796](https://github.com/redis/redis-adbc-driver/issues/796) and its fix,
[PR #797](https://github.com/redis/redis-adbc-driver/pull/797), which covered
unmanaged tables. See [spec](spec.md), [plan](plan.md),
[validation](validation.md).

## Problem

#796 found that on Search on Flex, `FT.SEARCH ... INKEYS` never matches a HASH
when the write that indexed it took its serialized size over 8 MiB. A later
write to that HASH, while it stays over 8 MiB, leaves the old document in the
index as a duplicate. Managed Flex rows of 8 to 24 MiB are allowed, and the
managed publication and read proofs count index documents. Could ghost or
duplicate documents make those proofs fail falsely, or cancel a missing
document so that a wrong proof passes? Are the Flex read paths affected? Does
the row-ID notification, an unchanged rewrite of a HASH, create a duplicate?

## Findings

Measured on the Flex test database, with the RAM database as a control, using
one HSET per large row (the driver writes each row image with one HSET in a
Redis Function).

1. **The proofs count documents.** Publication (`validateSnapshotTables`)
   waits for `FT.INFO num_docs` to equal the exact directory count, then for
   the `@__rowid:[1 +inf]` count to equal it. Compaction's index phase
   requires `num_docs` to equal its output directory. Reads check, per
   segment, `num_docs` and the directory count against the published row
   count (`snapshot_validation_batch.go`), and complete Flex candidate reads
   check `num_docs` and failures before and after each `FT.SEARCH`. A
   duplicate or a ghost raises those counts, so they fail closed: none can
   pass wrongly from an extra document unless a row's document is missing
   from queries without INKEYS. That never happened: a document that INKEYS
   misses is still counted and returned by every other query. So no proof
   can pass wrongly, but a duplicate makes one fail for good.
   - Deferred outputs (SQL writes and other ordinary private outputs): rows
     are written with no index; the final index is created empty and each row
     gets one unchanged row-ID HSET. A 9 MiB row indexed this way is a normal
     document: INKEYS matches it, and a second notification adds no duplicate.
   - Early Arrow append index: each row's single HSET indexes it. INKEYS
     misses the 9 MiB row, but `num_docs`, the row-ID count and
     `FT.SEARCH *` each count it exactly once, and publication passes.
   - Compaction's empty final index: the same, for each 9 MiB row it copies.
   - **Defect.** A compaction copy batch interrupted by a script runtime
     failure after some HSETs keeps a durable incomplete marker. The next
     worker copies that batch again into the same output HASHes under the
     output's final index. On Flex, a copied HASH over 8 MiB then has two
     documents, `num_docs` stays one above the directory, and the index phase
     fails with `background compaction index row count mismatch` on every
     step. The catalog has one compaction job, so compaction of every table
     stops behind it, and writers to a table would then wait at the
     eight-segment admission limit (not measured). Reproduced with the
     existing partial-copy fault injection; a real interruption needs an
     unexpected script runtime failure, so this path is rare.
2. **Reads.** No production managed read path uses INKEYS, and none is
   affected. Flex reads scan exact directories, or, for a pushed filter on a
   table without an overlay, take Search's complete candidates (no INKEYS)
   and recheck every row. A table keeps its overlay after DML, even once
   compacted to one segment, so its filters aren't pushed. Called directly on
   compacted indexes, the complete-candidate reader returned every
   INKEYS-missed match. Server reducers are off on Flex. `snapshotPageFilter`,
   whose candidates do use INKEYS, is wired only in tests: on the same indexes
   it kept none of 2 matches, and 1 of 3, so it must not be wired into Flex
   reads as it is. Duplicates aren't reached in normal operation, and reads
   fail closed on them.
3. **Notification.** No. An unchanged row-ID HSET of a 9 MiB HASH written
   before the index existed gave one ordinary document, and a second one
   added none. Rewriting a HASH whose own write indexed it over 8 MiB does
   duplicate it, which is what the compaction resume does.

Also measured: `DEL` of a HASH that INKEYS misses leaves its document in the
index (still returned by `FT.SEARCH *` and counted in `num_docs`). Managed
deletes of indexed rows go with their index (private output retirement, GC),
so no managed proof meets such a ghost.

## Desired behavior

- In Flex mode, or for a table Flex mode created (a plain index), a
  compaction job with an incomplete copy batch is not resumed in place. Its
  private output is retired, and the retained candidate is copied again into
  a fresh prefix and index.
- Default mode keeps the in-place resume for its own tables.

## Exclusions

- Search on Flex itself: INKEYS misses, duplicate and ghost documents.
- The publication readiness wait (`validateSnapshotTables`), which waits until
  the statement deadline rather than failing at once when `num_docs` exceeds
  the directory. No managed path writes an indexed private HASH twice, so it
  isn't reached.
- `snapshotPageFilter` stays test-only and unchanged.
- Unmanaged tables (#797); live tables, which Flex mode refuses.
