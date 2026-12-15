# Spec

2026-12-04; see [intent](intent.md), [plan](plan.md), [validation](validation.md) and the [inventory](inventory.md).

## Contract

Only test code and these records change. Nothing changes in driver code, SQL, options, storage or the Redis Functions inventory.

In default mode, every changed test keeps the assertions it had. A Flex branch is taken only when the harness connection reports `adbc.redis.flex=true` (`h.isFlex()`), or when the ACL harness's management-API oracle reports Search on Flex (`aclHarness.searchOnFlex()`, from #827).

## Classification

Every leaf test that failed in run 1 is in the [inventory](inventory.md), with its outcome in run 2. A failure is one of two kinds:

- **(a)** The test asserts a default-mode plan, capability or fixture that Flex mode deliberately does not use or refuses ([Flex scope](../../../redis-flex.md)). The test gets a Flex expectation, described below.
- **(b)** Flex mode loses a plan it should keep, or returns a wrong result. The test stays as it is and keeps failing on Flex, and the bug is filed separately:
  - [#828](https://github.com/redis/redis-adbc-driver/issues/828): `pg_relation_size` and `pg_total_relation_size` fail in Flex mode.
  - [#829](https://github.com/redis/redis-adbc-driver/issues/829): an empty uncorrelated `IN (SELECT …)` still reads every row of a Flex overlay table.
  - [#830](https://github.com/redis/redis-adbc-driver/issues/830): grouping sets read the table once per set, because `groupingPlan.indexable` predicts index aggregation in Flex mode.
  - [#831](https://github.com/redis/redis-adbc-driver/issues/831): a filtered scan of a single published baseline without ORDER BY or LIMIT reads every row. No test in the suite fails on it; a reviewing agent found it in the code, and a throwaway probe confirmed it (see [validation](validation.md#b-failures)).
  - `TestSQLTagLongValues`: Search on Flex fails to index a TAG value whose 4,096-byte cut splits a UTF-8 character. This is upstream, so it goes to the internal tracker rather than to this repository; it is filed there as MOD-22185. See [validation](validation.md#b-failures).

## Flex expectations

### Refusals

Flex mode refuses the following with `NotImplemented` and the text "Flex mode does not support <operation>":
- `ALTER TABLE` (except a single rename with `rename_rekey=true`), `CREATE INDEX` and materialized views;
- live HASH tables and foreign indexes;
- adopted or application-index reads through the range reader.

A test that reaches one of these asserts the exact refusal and then skips the rest:
- `skipFlexRefusal(t, flex, err, operation)` fails the test on any other error, and on success. In default mode it fails on any error.
- `execOrSkipFlex(sql, operation)` runs the statement in default mode. In Flex mode it requires the refusal and skips.
- `skipFlexStatement(sql, operation)`, Flex mode only, sends the statement through the harness. Use it where the default path sends it some other way (a store, staged work, another connection).
- `registerLiveOrSkipFlex` does the same for `RegisterLiveHashes`.

When a test has more checks after the refused step that don't depend on it, it uses one of these instead and keeps going:
- `checkFlexRefusal` reports an error unless the error is the refusal.
- `flexRefusalOr(operation, want)` gives the expected error text in a table of expected errors, for example in `TestSQLErrorStates`.

### Server refusals on Flex

Search on Flex rejects `FT.DROPINDEX … DD` itself ("DD is not supported in Redis Flex"), as [Flex scope](../../../redis-flex.md) records. On a Flex database, decided by the management API, `TestACLSearchCommandsAndKeys` expects that refusal for its read-only user and checks that the rows stay. Default mode still requires the read-only user's DD to delete them.

### Statements rejected before Flex mode sees them

An ALTER TABLE whose target type name is itself invalid (`TYPE RECORD`, `TYPE VARCHAR(0)`) fails while the type is resolved. That happens before Flex mode's refusal, so `TestSQLErrorStates` checks those two SQLSTATEs in both modes.

### A store or connection in the connection's mode

- Stores built by tests take `flex: h.isFlex()`. A default-mode store refuses tables that Flex mode created ("was created in Flex mode"). It also sends `WITHCURSOR` and `SORTABLE`, which Search on Flex rejects.
- An application index's `PlainIndex` and SORTABLE attribute follow the mode (`appIndexDef`).
- Limited ACL readers can't create the detection index, so their detection is inconclusive. On a Flex database they get `adbc.redis.flex=true` (`aclHarness.connectReader`), as [Flex scope](../../../redis-flex.md) tells such users to do.
  - The decision uses the management API, not detection.
  - `connectReader` fails if the connection doesn't then report Flex mode.
  - `TestACLHashTools` passes the same option to its check and copy users.

### Cleanup after an early skip

A refusal skip ends a test before its own final DROP. Two tests could then leave state behind that broke later tests, so their cleanup is now registered before the statement that can skip:
- `TestSQLAlterCleanupResumes` left `it_resume`. That made `TestACLHashTools` fail, because its check user can't read that table's index. The extra cleanup is registered only in Flex mode. In default mode the test closes its first connection on purpose, and the reopened connection's existing cleanup drops the table.
- `TestSQLNewFeatureSQLStatesAndDependencies` dropped its owned sequence before the table that owns it.

### Plans Flex mode doesn't use

Flex snapshot reads traverse exact row-ID directories. Filtering, sorting and aggregation run in the driver, and ORDER BY without LIMIT materializes. Neither an index sort, Search candidates for overlays, late projection, FT.AGGREGATE nor WITHCURSOR cursors is used.

Where a test asserted one of these plans, it now asserts what Flex mode does instead and keeps checking the results:

| Plan asserted in default mode | Flex expectation | Tests |
|---|---|---|
| index aggregates (FT.AGGREGATE) | `h.indexAggregates(mode)`: never in the index | exact sums, expression traversal, grouped subquery, grouping sets, interval aggregates, issue bugs, NaN, rounded groups, `SelectDistinct`, `ScalarFunctions`, TAG exactness |
| Search terms for a predicate on an overlay table | query `"*"` with the whole WHERE as residual, only when the table is an overlay | `TestSQLInexactConstantPushdown`, `TestTimestampTextOffsetSQL` |
| TAG prefix pushdown `@s:{ab01*}` | `"*"` with residual. Search on Flex refuses TAG prefix queries (`SEARCH_FLEX_UNSUPPORTED_QUERY`), so the expansion profile fails and the driver checks every row | `TestSQLTagPrefixExpansion` |
| empty-tag lookup `@s:{""}` | `"*"` with residual. Flex's plain TAG indexes have no INDEXEMPTY | `TestSQLTagExactness` |
| index-sorted tie runs | no tie work (`tieWork{}`); ORDER BY without LIMIT materialized | `TestSQLOrderByRounded*` |
| streamed ORDER BY (`n == -1`) | the materialized row count | `TestSQLStreamResults` (ORDER BY, NULL order) |
| Search-candidate partitions | exact directories, no row-ID Search queries | `TestSnapshotPartitionFilteredCandidates` |
| HASH-scan fallback or Search ranges for a managed read | exact directory (`flexSnapshotTable`), no ranges, no `hashScan` | partition readiness, partition balance (equal spans) |
| the pinned statement context for checked parallel inputs | the Flex snapshot's read context | `TestSQLCheckedParallelInputs` |
| an ORDER BY __rowid segmented stream with a Search cursor | the unordered exact-directory stream, in row-ID order | `TestSQLStreamSnapshotLifetime` |

`skipFlexPlan(t, flex, plan)` ends a test, or a subtest, only where the test finds that its fixture didn't select the plan under test, just before it would fail. In default mode it does nothing, so the failure stands. It is used where nothing else is left to check, or where another test covers Flex mode's own path:
- Search cursor ownership in `TestSQLStreamResults` and `TestUnionAllStreamLifecycle`. `TestSQLDirectoryStreamLifecycle` covers Flex's directory streams, single-table and UNION, through finish, release, cancel, close and error.
- Late projection in `TestLateProjectionDeletedAndCancelled`.
- Wide HASH page prefetch in `TestPrefetchDetectsDropAfterProducerEOF`.
- `TestPrefetchUpdateDeleteAfterDiscovery`, which drives the FT.AGGREGATE cursor-page discovery primitive outside a statement snapshot.
- Search `COUNT(DISTINCT)` reducers in `TestSQLExactCountDistinct`, `TestSQLDistinctPagesAndShards` and `TestSQLDistinctTupleResidual`.
- Search aggregate cursors in `TestSQLPartitionedGroupCapRecovery` and in `TestSQLPartitionedWorkersTopKAndCleanup`. In Flex mode the second first checks that the uncancelled aggregate succeeds and releases its worker grant.
- The missing-index error in `TestSQLParallelAggregates`. Flex mode reads that unfiltered aggregate from exact directories and never consults the index; the test first checks that no worker leaked.
- The stream top-K diagnostics: the aggregate-cap HASH-scan fallback in `TestSQLExecutionDiagnosticsAndStreamTopK`, and the parallel top-K row-ID ranges in `TestSQLParallelExactTopK`.

### Shared scans, late projection and NULL order

Some tests check the default mode's bounded Search row-ID ranges, its cursors, late projection and the NULL-order proof for an index sort. In Flex mode they check that the read is a plain exact-directory scan (`checkFlexDirectoryScan`):
- no ranges;
- no Search sort (`sortBy`);
- no HASH-scan fallback;
- `flexSnapshotTable`;
- `openScan` pages the directory (`it.delta`).

| Test | Flex expectation |
|---|---|
| `TestSharedScanUnrestrictedCapStillBoundsSort` | the directory scan whatever the cap, still reading rows |
| `TestSharedScanFallbacksAndPushdown` | the directory plan for an unsupported ordering or window. A selective predicate on the single published baseline keeps its Search terms (the Flex complete-candidate filter) and has no ranges. The direct-key lookup, the layout guards and the results are unchanged. |
| `TestSharedScanMeasurement` | skips the `bounded_primitive` mode, whose cleared descriptor row count Flex's directory reader rightly refuses. The `directory` mode, Flex's own plan, still checks 5,000 ordered rows, directory reads and no FT.AGGREGATE. |
| `TestSharedScanMultiPageCursor` | the directory scan, no aggregate cursor, and all 25,000 rows in order across pages |
| `TestSnapshotOrderedLateProjectionGlobalLimits` | an overlay with no late projection, Search sort or pushed limit, read from exact directories; the pinned and public rows are checked |
| `TestSnapshotNumericNullOrderVisibility` | sorted and limited in the driver (`flexDriverOrder`), so no NULL-order proof is needed; every result and negative check is unchanged |
| `TestSnapshotNumericNullOrderUnavailableProof` | in every mode, the read runs through the hooked store with no FT.AGGREGATE and no proof probes. `snapshotOrderNoNulls` runs only for an index sort, which Flex mode never plans. Flex's own readiness and incomplete-index refusals are covered by `TestSnapshotPageReadinessStrict` and `TestFlexCompleteCandidateReplyIntegrity`. |

## Circularity

`h.isFlex()` reads the connection's own mode. An expectation keyed on it is not circular, for these reasons:

- Detection is checked against an independent oracle. `TestACLFlexDetection` compares the deciding user's mode with the management API's `bigstore` and `search_on_bigstore` (#827). It passed in run 2. `TestFlexAutoDetectOnFlex` and `TestFlexAutoDetectOnRAM` cover detection too.
- Each Flex expectation states a documented design, or a server refusal shown in [validation](validation.md), rather than whatever the code returns. For example, "never aggregates in the index" follows from `indexAggregate` returning early in Flex mode, and the docs say so.
- Refusal skips require the exact status and operation. A different error, or success, fails the test.
- Results are still checked in Flex mode wherever the test checked them.
- On RAM, `h.isFlex()` is false and every default-mode assertion runs. The [validation](validation.md) RAM run shows that.

## Risks

- A refusal skip ends a test early. Tests that used ALTER TABLE, CREATE INDEX or materialized views only to set up a fixture lose their later Flex checks. Those tests are listed as follow-ups in [validation](validation.md).
- If Flex mode gains a plan, for example index sorting or prefix pushdown on a future Search on Flex, the matching Flex expectations fail. That is intended: they must be revisited along with the change.
- One run on one Software version (8.2.6-58), on a single-shard fixture.
