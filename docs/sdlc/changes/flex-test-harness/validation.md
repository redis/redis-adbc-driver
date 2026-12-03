# Validation

2026-12-02; see [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Fixture

The fixture is the one described in
[flex-auto-detect's validation](../flex-auto-detect/validation.md#fixture):
- one local single-node Redis Software 8.2.6-58 cluster (Redis 8.8.0, Search
  8.8.8) with verified active 4x QPF, in Docker Desktop on an Apple-silicon
  Mac;
- clients in Linux containers in the server's network namespace;
- two disposable test databases:
  - **Flex test:** 1 GiB, 256 MiB in RAM, `bigstore_version` 2,
    `search_on_bigstore` true. Its environment sets `REDIS_FLEX_URI`,
    `REDIS_SNAPSHOT_URI` and `REDIS_SNAPSHOT_FLEX=true`, with no `REDIS_URI`.
  - **RAM test:** `REDIS_URI` and `REDIS_SNAPSHOT_URI`.

The runner mounts only `go/`, so the four tests that read `../docs` skip.

## Static checks

`gofmt -l` printed nothing and `go vet ./...` was clean after the last change.

## Focused runs on Flex

All runs used `go test -count=1 -p 1 -v` on the Flex test database.
- The 31 tests still failing after the refusal and fixture fixes, rerun after
  the plan changes: 21 passed, 8 skipped with their reasons, and 2 failed.
  - `TestFlexReadRobustness/cancel`: its fault never fired. My retry change
    had left an idle execution pool built with the previous subtest's dialer.
  - `TestUnmanagedWideFullAggregateProjection`: the worker-grant check. Flex's
    serial reader reserves no grant.
- With both fixed: both passed, including all three robustness subtests.

## Full suite on Flex

`./...`, 770 s. At the top level 1312 tests passed, 779 skipped and 17 failed.
Every other package passed.

The 17 failures:
- #784 (unmanaged Arrow create and replace): 15. These are
  `TestUnmanagedArrowCreate*` (10), `TestUnmanagedSourceOptionClearManagedDefault`
  and `TestUnmanagedArrowReplace*` (4).
- #785 (64 MiB row ceiling): `TestSnapshotUtilitySingleRowByteBoundary`.
- `TestSnapshotCompactionQueueSustainsTwoTablesWithoutCallerRetries`:
  `SEARCH_DISK_CREATION Cannot create disk index: write-buffer budget exceeds
  Search disk maximum memory`. This is the server refusing a disk index on
  this small database (#577), not a harness gap. It passed in the earlier full
  run on #787's branch and failed in #786's run on main, so it depends on what
  disk indexes exist at the time.

Top-level skips, by reason (779):
- **Missing environment** (741). The Flex environment sets no RAM or cluster
  endpoint, and opt-in suites need their own variables:
  - `set REDIS_URI to run SQL integration tests`: 605;
  - `REDIS_SNAPSHOT_CLUSTER_URI`: 33;
  - other suites that need `REDIS_URI`: 13;
  - opt-in profiles, benchmarks and fault fixtures: 72;
  - the owned Software API reader lease model gate: 6;
  - helpers that run only as their parent's subprocess: 8;
  - `../docs` not mounted: 4.
- **Flex mode** (38): 28 refusals, 9 plans and 1 existing skip.
- **Refusals asserted in Flex mode:**
  - live HASH tables: 13;
  - ALTER TABLE: 11;
  - foreign indexes: 3;
  - row IDs beyond 2^53: 1.
  - The CREATE INDEX refusal is an assertion, not a skip.
- **Plans Flex mode doesn't use**, each skipped after its results or Flex plan
  were checked:
  - sorted index candidates: 2;
  - late projection: 2;
  - sort-capacity probes, Search reducers, unmanaged typed aggregate inputs,
    and the spilling unmanaged `COUNT(DISTINCT)`: 1 each;
  - the plain-index descriptor refusal: 1 subtest;
  - the client row-filter comparison with Search's aggregate FILTER: 1.
- **Existing Flex skip:** "Flex allocator retains its 2^53 ceiling": 1.

## Full suite on RAM

`./...`, 520 s: every package passed except `go`, where one test failed.
`TestSQLRekeyDbtPattern` reported "renaming to the same name moved the rows".
The test reads the table's prefix, renames the table to its own name, and
reads the prefix again; the two reads differed. It touches none of this
change's helpers. On RAM, `rawClient` resolves to the same URI as before, and
`inspectionSnapshot` builds the same non-Flex store. It passed 5 of 5 times
when rerun alone. A likely cause is background compaction installing a new
segment between the two reads, but that isn't confirmed.

A second full run with `-v` took 523 s and every package passed. At the top
level 1959 tests passed, 149 skipped and none failed. No skip on RAM came from
the Flex helpers: none of the 149 skip messages mention Flex mode.

## Limitations

- The skips are counted from one run's `-v` output. Subtest skips appear
  under their parents in the totals.
- This is one single-node fixture. Multi-shard Flex, Redis Cloud and CI
  (#778's step 4) aren't covered.
- The Flex counts asserted (four `FT.INFO` calls per point read, no worker
  grant) describe the stopgap's current reader. They aren't performance
  claims.
- No benchmarks were run.
