# Validation

2026-12-03; see [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Fixtures

The Flex and RAM test databases described in
[flex-test-harness's validation](../flex-test-harness/validation.md#fixture)
(Redis Software 8.2.6-58, Redis 8.8.0, Search 8.8.8, verified 4x QPF; Flex:
1 GiB with 256 MiB in RAM), with clients in Linux containers in the server's
network namespace.

## Measurements

Throwaway no-writes functions on both databases (the figures in the
[intent](intent.md#findings)):
- One call, heap collected first: Flex accepted at most about 56.5 MiB of keys
  and arguments; RAM accepted 80 MiB, the largest size tried.
- Twelve calls back to back at each size, shaped like a row batch, with five
  small calls between them and no collection: 16, 20, 24, 26 and 28 MiB all
  passed, with the heap before each call holding the previous call's
  arguments (up to 28.97 MiB). At 30 MiB, 8 of 12 were refused (`keys and
  arguments would exceed Lua memory limit`). At 32 MiB the heap was 0.97 MiB
  before every call and none were refused.

## Before the fix

- The Flex full suite run for #784 on 2026-12-03 failed
  `TestSnapshotUtilitySingleRowByteBoundary`: the 64 MiB row was refused with
  `keys and arguments would exceed Lua memory limit`.
- With the call-site checks removed, the three new unit tests failed: the
  oversized managed batch was sent as an FCALL, the oversized source row got
  past the size check, and the oversized journal page sent a command.
- With the ceiling set to 30 MiB, the boundary test failed on Flex: Redis
  refused the second row at the ceiling right after the first, with the same
  Lua memory error. At 24 MiB it passed.

## Tests

- **Unit:** `TestFlexRowBatchCallCeiling`, `TestFlexSourceInsertRowCeiling`
  and `TestFlexImportJournalCallCeiling` use a fake client. In Flex mode the
  call at the ceiling is one FCALL of exactly 25,165,824 bytes of keys and
  arguments, and one byte over sends nothing. In default mode the same calls
  aren't refused by the driver. The unit-only pass (`env -u REDIS_URI -u
  REDIS_SNAPSHOT_URI -u REDIS_FLEX_URI go test -count=1 -p 1 ./...`) passed in
  every package. `gofmt -l` printed nothing; `go vet ./...` was clean.
- **Boundary test:** `TestSnapshotUtilitySingleRowByteBoundary` uses the
  mode's ceiling. On Flex it writes two rows at 24 MiB back to back, then
  requires the driver's InvalidArgument refusal one byte over, with no
  mutation. It passed on Flex and on RAM (64 MiB, the function's refusal).
- **Focused runs** (`-run 'TestSnapshotUtility|TestFlexRow|TestFlexSource|TestFlexImport|TestSnapshotImport|TestSnapshotClusterImport|TestSnapshotForeign|TestSnapshotHashImport|TestManagedHashImport|TestManagedForeignImport|TestManagedImport|TestUnmanaged'`):
  - RAM: 157 passed, 15 skipped, none failed.
  - Flex, at the earlier 32 MiB ceiling: 131 passed, 26 skipped and 15
    failed. The failures are #784's unmanaged Arrow tests (`SEARCH_QUERY_BAD
    Disk index does not support NOINDEX fields`), whose fix is in #794 and not
    on this branch.
- **Software Flex, full suite** (`-count=1 -p 1 -timeout=30m ./...`, 24 MiB
  ceiling): 1318 passed, 782 skipped and 16 failed at the top level; every
  other package passed. `TestSnapshotUtilitySingleRowByteBoundary` passed.
  The failures are known and unrelated: #784's 15 unmanaged Arrow tests (fixed
  in #794, not on this branch) and
  `TestSnapshotCompactionQueueSustainsTwoTablesWithoutCallerRetries` (the
  disk-index capacity refusal, #577).

## Limitations

- One single-node Flex database. Whether the limit follows the RAM portion,
  shard count or another setting isn't established; multi-shard Flex and
  Redis Cloud weren't run.
- Redis Open Source wasn't run: default mode is unchanged, and the unit tests
  cover it.
- Function calls that carry metadata or control data, not rows, keep their
  own limits.
- A heap that other scripts fill can still make Redis refuse a call under the
  ceiling; that is a direct error and nothing is replayed.
