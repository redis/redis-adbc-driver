# Validation

2026-12-03; see [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Fixtures

The Flex and RAM test databases described in
[flex-test-harness's validation](../flex-test-harness/validation.md#fixture)
(Redis Software 8.2.6-58, Redis 8.8.0, Search 8.8.8, verified 4x QPF; Flex:
1 GiB with 256 MiB in RAM), with clients in Linux containers in the server's
network namespace.

## Index definitions on Search on Flex

Checked with a throwaway test on the Flex database, each index created with
`SKIPINITIALSCAN` before its rows were written:
- `SCHEMA a TAG NOINDEX`: refused, `SEARCH_QUERY_BAD Disk index does not
  support NOINDEX fields`.
- `SCHEMA a TAG`, `SCHEMA <absent field> TAG` and `SCHEMA <absent field>
  NUMERIC`: accepted. For each, `FT.SEARCH <index> * INKEYS 1 <key>` counted
  every row as a member (a row with the field, one without it, an empty value,
  a 1 MiB value and `x,y`), a missing key as none, and `FT.INFO` reported 5
  documents and no indexing failures.

## Before the fix

The Flex full suite at `ec68d0de` failed the 15 tests listed in #784 (see
[flex-test-harness's validation](../flex-test-harness/validation.md#full-suite-on-flex));
the 2026-12-03 Flex run for #793 reported the same 17 failures.

## Tests

- **#784's 15 tests on Flex, plus the other unmanaged Arrow create and
  replacement tests** (`-run '^(TestUnmanagedArrowCreate.*|TestUnmanagedSourceOptionClearManagedDefault|TestUnmanagedArrowReplace.*)$'`):
  20 passed. `TestUnmanagedArrowReplacePermissionPreflight`'s four subtests
  skipped, as before: they need a Software API principal.
- **Second replacement:** `TestUnmanagedArrowReplaceSchemaDataTTLAndOwnership`
  now replaces the table again, over the membership index the first
  replacement built. With the preflight exception disabled it failed on Flex
  (`replacement of unmodeled or aliased index attributes is not supported`);
  with it, the test passed on Flex and RAM.
- **Unit:** `TestUnmanagedMembershipIndexShape` covers both modes' schema and
  attribute checks. The unit-only pass (`env -u REDIS_URI -u
  REDIS_SNAPSHOT_URI -u REDIS_FLEX_URI go test -count=1 -p 1 ./...`) passed in
  every package. `gofmt -l` printed nothing; `go vet ./...` was clean.
- **Software RAM:** the unmanaged Arrow tests and
  `TestUnmanagedLiveSourceWrites`: 43 passed, none skipped or failed.
- **Software Flex, full suite** (`-count=1 -p 1 -timeout=30m ./...`): 1330
  passed, 782 skipped and 2 failed at the top level; every other package
  passed. The two failures are known and unrelated:
  `TestSnapshotUtilitySingleRowByteBoundary` (#785) and
  `TestSnapshotCompactionQueueSustainsTwoTablesWithoutCallerRetries` (the
  disk-index capacity refusal, #577).

## Limitations

- One single-node Flex database; multi-shard Flex and Redis Cloud weren't run.
- Redis Open Source wasn't run: default mode's index definition and checks are
  unchanged, and the unit test covers them.
- On Flex, `FT.SEARCH … INKEYS` didn't count a HASH holding a field of 8 MiB
  or more (4 MiB was counted) with either index shape, though `FT.SEARCH *`
  and `num_docs` did; RAM counted them. This affects every unmanaged Flex
  read and isn't changed here.
