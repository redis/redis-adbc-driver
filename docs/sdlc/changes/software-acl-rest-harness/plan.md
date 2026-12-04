# Plan

2026-12-04; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

## Files

- New `go/acl_software_integration_test.go`: management API users, shard ACL
  LOG reads and `ACL DRYRUN` waits.
- `go/acl_integration_test.go`: the Software path in `user`, `userURI`,
  `denials`; new `setRules` and `username`; the Software form in
  `TestACLClientName`.
- `go/partition_prune_integration_test.go`, `go/partitions_integration_test.go`,
  `go/statistics_integration_test.go`: mid-test `ACL SETUSER` becomes
  `setRules`.
- `go/partition_retained_store_integration_test.go`: AUTH name from
  `username`.
- `go/rbac_integration_test.go`: fallback to `REDIS_SOFTWARE_API`.
- `go/software-setup.sh`: API certificate and the two new exports.
- `go/partition_retained_api_integration_test.go`,
  `go/timeout_integration_test.go`: current snapshot-protocol expectations.
- `go/redis_functions_oom_integration_test.go`: wait for per-shard maxmemory.
- `go/snapshot_import_failure_integration_test.go`: drain the reaper queue
  before checking that the failed index was reclaimed.
- `scripts/snapshot_reader_acl_model.py`, `scripts/snapshot_acl_scope.py`:
  the protocol-17 layout, and fail instead of passing on skips.
- `docs/driver-reference.md`, `docs/sql-rbac.md`: protocol-17 key and index
  names in the ACL recipes.

## Order

1. Probe Software by hand: REST user creation, `user:<uid>` enforcement, the
   shard-cli ACL LOG and DRYRUN replies, and which ACL rules the API accepts.
2. Implement the harness; run the ACL and RBAC tests on a dev fixture until
   they pass with no skips and no principals left behind.
3. Run the CI layout (four snapshot shards, then three ordinary shards) on
   fresh fixtures.
4. Run each opt-in correctness gate on its documented fixture: Flex (full
   suite on the Flex database, restart, actual Search cap), three-node Flex
   failover, the Software principal scripts, the OSS standalone and OSS
   Cluster gates, and the Cluster API fixture.
5. Fix the tests those runs show to be stale; rerun them.
6. gofmt, `go vet`, unit-only pass, docs check.

## Remaining work

- Run the Cluster API fixture with a current license that permits six shards.
- See the full list under [validation](validation.md#not-run).
