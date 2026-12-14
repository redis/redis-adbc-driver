# Specification

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

Driver behavior, unchanged:

- A same-name `RENAME TO` returns before any write (`go/alter.go:174`), with or without
  `adbc.redis.rename_rekey`.
- A compaction install sets the table's `KeyPrefix`/`IndexName` to the merged head
  (`go/snapshot_compaction.go:647`).
- With segments of 4, 1, 1 and 1 rows, `snapshotCompactionSourceStart` chooses a full merge,
  so every segment is replaced, including the head.

`TestSQLRekeyDbtPattern` (`go/rekey_integration_test.go`):

- **After the writes, in each run.** The test holds an inspection pin on the renamed
  generation from just before the INSERT/UPDATE/DELETE until the key count. The base cannot be
  reclaimed while it is pinned, so `prefixKeyCount(base) == 4` still proves that the deltas
  went to new segments. A delta written under the base prefix would still raise the count.
- **Same-name rename.** The test stops the connection's compactor
  (`stopMatviewTestMaintenance`) and drains compaction (`snapshotDrainCompactionTest`). It
  requires fewer than `snapshotCompactionTrigger` segments, so no worker can replace them. It
  then compares the table's complete `snapshotSegments()` list (every prefix, index and row
  count) before and after the rename. Before, it compared only the head prefix.

Acceptance:

- Compaction forced between the two reads reproduces the reported failure on the old
  assertion. Compaction and a reap forced after the writes make the old count check fail.
- With the change, both forced cases pass.
- A temporary driver mutation that makes a same-name rename rekey fails the new check.
- `-count=20 -run '^TestSQLRekeyDbtPattern$'` passes on a RAM Redis Software database with
  verified 4x QPF.
