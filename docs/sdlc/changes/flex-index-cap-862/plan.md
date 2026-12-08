# Plan

2026-12-07; see [intent](intent.md), [spec](spec.md) and [validation](validation.md).

## Files

- `go/flex_index_cap.go`: `isSearchDiskCreation`, SQLSTATE `53000` and `indexCreateError`.
- `go/flex.go`: detection at the cap; `configureSearch` returns a `flexProbe` and opens Flex mode without the probe at the cap.
- `go/database.go`: the open-time warning. `go/unmanaged.go`: the adoption checklist warning.
- `FT.CREATE` sites using `indexCreateError`: `go/store.go` (create, TRUNCATE), `go/snapshot.go`, `go/snapshot_append_index.go`, `go/snapshot_compaction.go`, `go/rekey.go`, `go/alter_type.go`, `go/unmanaged_ingest_source.go`, `go/unmanaged_replace.go`.
- Reclamation: `go/snapshot.go` (`reapSnapshotBudget` progress), `go/snapshot_search.go` (orphan drop result), `go/snapshot_compaction.go` (cadence and `Close` drain), `go/connection.go` (`closeSnapshotCompactor`).
- Field budget: `go/store.go` (`flexIndexFieldBudget`, `indexAttrArgsMirror`, `keyTagMirrorBudget`).
- Tests: `go/flex_detect_test.go`, `go/flex_index_cap_test.go`, `go/flex_key_tags_test.go`, `go/flex_index_cap_integration_test.go`, and the `configureSearch` callers in `go/flex_mode_test.go`, `go/flex_integration_test.go`, `go/flex_detect_integration_test.go`.
- Docs: `docs/redis-flex.md`, `docs/driver-reference.md` (error table).

## Order

1. Capture the failing detection cases on `main`'s detection, then fix detection and the capability probe.
2. Add the resource error and use it at every driver `FT.CREATE`.
3. Report reclamation progress; keep the worker's active cadence while it progresses; drain at `Close`.
4. Add the field budget.
5. `gofmt`, `go vet ./...`, the unit-only pass.
6. On two dedicated EC2 m7i.4xlarge hosts (owner-tagged at creation): a 256 MiB Software Flex fixture for `TestFlexIndexCap` and the `^TestFlex` tests; a 512 MiB fixture for `flex-uri-suite.sh`; CI's Software RAM layout on the other host. Then the root `REDIS_URI` suite on a 256 MiB Flex fixture, this change against its base, to measure the cap failures the issue reported.
7. Terminate the hosts and record the runs in [validation](validation.md).
