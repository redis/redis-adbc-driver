# Plan

2026-12-09 (base main `be4a893e`); see [intent](intent.md), [spec](spec.md),
[validation](validation.md).

1. Find the keys a live read uses (`live.go`, `live_schema.go`,
   `live_create_claim.go`) and check which workspace keys could end in
   `:live_schemas` (`snapshot.go`, `snapshot_import_spool.go`, `store.go`).
2. Decide default or option (see [intent](intent.md)).
3. Failing first: `TestSnapshotReaderLiveTables` (`go/rbac_test.go`) and
   `TestReaderACLCommand` (`go/cmd/redis-adbc/main_test.go`) against an API
   skeleton whose option is ignored.
4. `go/rbac.go`: `rbacLiveReaderACL`, `SnapshotReaderOptions`,
   `SnapshotReaderPermissionsFor`. `go/cmd/redis-adbc/reader_acl.go`:
   `-live-tables`. `scripts/snapshot_reader_acl.py`: `live_tables`.
5. `go/live_reader_acl_integration_test.go`: `TestACLLiveTablesReader`.
6. Docs: [live table permissions](../../../live-hash-tables.md#permissions) and
   [ACL users](../../../driver-reference.md#acl-users). Leave the paragraph's
   refusal sentences to #929.
7. Validate on a dedicated Software fixture; record in
   [validation](validation.md).
