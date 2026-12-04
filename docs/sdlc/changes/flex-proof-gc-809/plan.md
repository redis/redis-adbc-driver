# Plan

2026-12-04 (base main `17573a06`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. On the EC2 Flex host used for #805's TPC-H suite, load TPC-H SF1 with main `42ef6b47` on a fresh database. Record each index's `FT.CREATE`, its GC cycles (shard log), its disk store's compactions (snapshot sequence, input and output records), the proof (shard `SLOWLOG`) and `FT.INFO` after the load.
2. Force the overlap with a test-only build that repeats the proof until a GC cycle completes. Load `orders` alone on a fresh database and record the same.
3. Read, without changing their databases or files, the same records on the six other #805 TPC-H hosts that loaded with main that day, and compare hosts whose first `lineitem` cycle merged nothing with those where it merged.
4. Implement the bounded wait before the proof (`go/flex_index_gc.go`, `validateSnapshotTables`), with unit tests and a Flex integration test that fails without the wait.
5. Run the focused tests on a separate Flex database on the same cluster, created and deleted through the management API. Run the unit-only pass, `gofmt` and `go vet`.
6. Load TPC-H SF1 with the fix on a fresh database and check the compaction gate with no outside writes, the exact proof, QPF before and after, and the library SHA-256.
7. Evaluate #809's proposed early stop in the harness compaction gate against these measurements (not adopted; see [spec](spec.md#harness-gate-unchanged)).
8. Report the upstream Search behavior to the Search team, outside this repository.
