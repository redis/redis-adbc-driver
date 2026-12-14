# Plan

Date: 2026-12-04. Source base: `17573a06`. Author: Claude. See [intent](intent.md),
[spec](spec.md) and [validation](validation.md).

1. Capture the failures first: `go/live_rebuild_integration_test.go`
   (`TestLiveManagedWritesReadLiveTables`, `TestLiveRebuildSequence`) and the
   updated expectations in `go/live_integration_test.go`,
   `go/live_merge_integration_test.go` and `go/live_schema_integration_test.go`.
   Commit them before the fix.
2. #815: mark FROM-item lookups as source reads (`go/bind.go`) and allow only
   those in a managed write scope (`go/live.go`).
3. #816 sources: type the isolated store's refusal (`go/store.go`) and resolve it
   through `liveManagedSources` (`go/live_sources.go`, `go/exec.go`) for live
   writes and live `CREATE TABLE … AS SELECT` (`go/live.go`,
   `go/live_create.go`).
4. #816 TRUNCATE: `go/live_truncate.go`, routed from `go/live_ddl.go`; reuse the
   live DELETE function so the Redis Functions inventory is unchanged
   (`go run ./internal/cmd/genfunctions -check`).
5. #816 prefixes: `defaultLivePrefix` with a per-table ID (`go/live_create.go`),
   unit checks in `go/live_schema_test.go`.
6. #816 views: `redis_live` uses the live-schema refusal (`go/temp.go`).
7. Docs: `docs/live-hash-tables.md`, `docs/managed-vs-unmanaged-tables.md`.
8. Verify on dedicated EC2 hosts with Redis Software and verified 4x QPF: focused
   tests on the base (must fail) and the fix (must pass), the related suites, the
   CI shard layout and the unit pass. Record results in [validation](validation.md).

Pipeline adapters (for example dbt's) may update their expectations once this
is released; that work is outside this repository.
