# Validation

2026-12-03; see [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Fixtures

The Flex and RAM test databases described in
[flex-test-harness's validation](../flex-test-harness/validation.md#fixture)
(Redis Software 8.2.6-58, Redis 8.8.0, Search 8.8.8; Flex: 1 GiB with 256 MiB
in RAM). Go tests ran in Linux containers in the server's network namespace.
QPF and Search workers were not re-verified in this session; no timing is
reported. Every large row is written by one HSET.

## Measurements

`TestFlexManagedLargeHashes` audits every managed row index after each step:
directory count, `FT.INFO num_docs`, the publication proof's
`@__rowid:[1 +inf]` count, the keys `FT.SEARCH *` returns, and a singleton
INKEYS count per directory row. On Flex:

| Write path | Rows (blob) | INKEYS missed | Documents |
|---|---|---|---|
| SQL INSERT, deferred index + row-ID notification | 1 B, 7 MiB, 9 MiB | none | 3 |
| Arrow append, early index (1 FT.CREATE, 3 row writes, 0 notifications) | 1 B, 7 MiB, 9 MiB | the 9 MiB row | 3 |
| Compaction after INSERT, UPDATE, DELETE | 7 MiB, 9 MiB, 9 MiB | both 9 MiB rows | 3 |
| Compaction of four INSERTs | 1 B, 9 MiB, 1 B, 9 MiB | both 9 MiB rows | 4 |

In every index, `num_docs`, the row-ID count and `FT.SEARCH *` each equaled
the directory, with no repeated key and no indexing failure, and SQL reads
returned every row. RAM matched every row with INKEYS and gave the same counts.

- **Complete candidates.** `openFlexSnapshotCandidates` for `@n:[2 +inf]` on
  the single-segment INSERT table returned rows 2 and 3. Called directly on
  the two compacted indexes, `@n:[4 +inf]` returned 3 and 4, and `@n:[2 +inf]`
  returned 2, 3 and 4, including every INKEYS-missed row. On those overlaid
  tables the planner pushed `*` (no Search filter).
- **Test-only page filter.** `snapshotPageFilter` kept 2 and 3 on the INSERT
  table, but none of 3 and 4, and only 3 of 2, 3 and 4, on the compacted ones.
- **Raw controls** (own index and keys): three 9 MiB HSETs under an index
  gave 3 documents that INKEYS all missed. After an unchanged HSET of one and
  a DEL of another, `num_docs` was 4 and `FT.SEARCH *` returned the rewritten
  key twice and the deleted key once; INKEYS matched the rewritten key. A
  9 MiB HASH written before a `SKIPINITIALSCAN` index, then given one and then
  a second unchanged HSET, stayed one document that INKEYS matched. On RAM:
  2 documents after the rewrite and DEL, no misses.

## Before the fix

`TestFlexCompactionIncompleteCopyLargeRow` on `main` (`d6410842`) with only
the test added, on Flex: the partial-copy fault left the 9 MiB row copied and
the incomplete marker set; the resumed drain failed with `I/O: [redis]
background compaction index row count mismatch`. It passed on RAM.

## Tests

- **Integration, Flex and RAM**
  (`go/flex_managed_large_hash_integration_test.go`), with the fix:
  - `TestFlexManagedLargeHashes`: the measurements above, asserting exact
    document counts, read results and complete candidates. Passed on both.
  - `TestFlexCompactionIncompleteCopyLargeRow`: on Flex the interrupted
    output was retired and reclaimed, the table compacted into a fresh prefix
    whose index counts each row once (INKEYS missed the 9 MiB row) and read
    back exactly. On RAM it resumed in place. Passed on both.
  - `-run 'Compaction|TestFlexManagedLargeHashes$'` (61 tests): on Flex, 55
    passed, 5 skipped (four opt-in profiles; one test needs `REDIS_URI`), and
    `TestSnapshotCompactionQueueSustainsTwoTablesWithoutCallerRetries` failed
    with `SEARCH_DISK_CREATION Cannot create disk index: write-buffer budget
    exceeds Search disk maximum memory` on an UPDATE. It fails the same way on
    unmodified `main` (`d6410842`) on this database today, as the
    [#743 record](../issue-743-flex-metadata-count/validation.md) found. On
    RAM, 57 passed and the four profiles skipped.
  - Before its update, `TestSnapshotSelectiveCompactionRepairsIncompleteTombstoneBatch`
    failed on Flex only at the same-output check (`takeover replaced durable
    output or lost its tombstone`); its counts and the deleted row were
    already correct. After the update it passed on both, with the tombstone in
    the fresh output on Flex.
- **Unit** `TestSnapshotCompactionRetiresIncomplete`: retires in Flex mode or
  for a plain-index table, resumes otherwise.
- **Unit-only pass** (`env -u REDIS_URI -u REDIS_SNAPSHOT_URI -u REDIS_FLEX_URI
  go test -count=1 -p 1 ./...`): every package passed. `gofmt -l` printed
  nothing and `go vet` was clean. No server function changed.

## Limitations

- Fault injection stands in for a real script runtime failure.
- The writer wait behind a stuck job was not measured.
- Rows of 9 MiB only; the 24 MiB row ceiling is [#795](https://github.com/redis/redis-adbc-driver/pull/795)'s.
