# Plan

2026-12-07 (base main `c5871a8a`); see [intent](intent.md), [spec](spec.md),
[validation](validation.md).

1. Reproduce: a Redis Software fixture switched to the OSS Cluster API (the #675
   recipe), `TestSQLRBACSelect` on unchanged code.
2. Capture the request as unit tests in `go/rbac_test.go`
   (`TestRBACReaderACLClusterTopology`, `TestRBACReaderBaselines`, a
   `legacy-baseline` mode of `TestRBACManagementBoundaries`); show the topology
   test fails on main.
3. `go/rbac.go`: `rbacClusterTopologyACL`, `rbacReaderACLWith`,
   `rbacLegacyReaderACL`, `rbacReaderPrefixes`; `readRole` records the baseline
   and `runPrivilege` uses it.
4. Tests that the connection failure hid: `rbac_snapshot_transport_test.go` and
   `rbac_lock_transport_test.go` assumed a single-endpoint client. Add
   `cloneStoreClient` and `addTestHook` (`sql_integration_test.go`), which hook
   a cluster's node clients as `rawClient` does.
5. `acl_integration_test.go`: reader fixtures keep exactly the commands each
   test requests, so the policy's topology commands are filtered like its base
   query commands (`readOnlyCommands` adds them on a cluster).
6. `legacy_baseline_keeps_its_form` subtest in `TestSQLRBACSelect`.
7. Docs: [SQL RBAC](../../../sql-rbac.md) and
   [driver reference](../../../driver-reference.md).
8. Validate on the Cluster API and proxy endpoints; record in
   [validation](validation.md).
9. PR closing #883. If #675 merged first, remove its known-failures line here;
   otherwise #675 drops it before merging.
