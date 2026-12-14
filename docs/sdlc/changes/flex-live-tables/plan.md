# Plan

2026-12-09; see [intent](intent.md), [spec](spec.md) and [validation](validation.md).

1. Capture the refusal: `TestLiveFlexMode` failed on Flex with `Flex mode does not support live HASH tables (0A000)`.
2. Remove the Flex refusals:
   - `database.go`: `flexRefusals` keeps the `foreign_indexes` refusal.
   - Also `connection.go`, `live.go`, `live_create.go`, `live_evolve.go` and `partition_live_hash.go`.
3. Build plain live indexes in Flex mode (`live.go`: `liveIndexArgs`, `liveIndexAttrArgs`, `setLiveIndexMode`; also `live_create.go`, `live_evolve.go`, `unmanaged_replace.go`). Refuse plain live tables on default-mode connections. Carry the Flex flag into `liveExecutionStore`.
4. Keep INKEYS misses that may be over 8 MiB as live candidates (`liveCandidates`, `flexInkeysSizes` in `flex_inkeys.go`).
5. Live write bounds:
   - `unmanaged_insert.go`: the 8 MiB refusal skips live rows; `rowCallSize` is shared.
   - `adopt_write.go`: live SQL INSERT in Flex mode checks every row against `rowCallBytes` before writing.
   - Each case failed first on Flex: a 25 MiB live SQL INSERT succeeded, and a 9 MiB live Arrow append was refused with the unmanaged 8 MiB error.
6. Make the live tests Flex-aware (`sourceImage`, FT.ALTER replacement, matview refusal, the snapshot command guard) and add `TestLiveFlexMode`.
7. Run unit tests and the live, unmanaged and adoption sets on a Software Flex fixture and a Software RAM fixture, both with verified 4x QPF. Fix what they find.
8. Update [Redis Flex](../../../redis-flex.md#live-hash-tables), the [live HASH tables](../../../live-hash-tables.md) page, [shared read snapshots](../../../shared-read-snapshots.md), [partition coverage](../../../partition-coverage.md), the [driver reference](../../../driver-reference.md) and the README.
