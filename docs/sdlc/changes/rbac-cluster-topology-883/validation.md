# Validation

Date: 2026-12-07. Source base: `c5871a8a` (`main`). Tested tree: this change as
an uncommitted working tree on `c5871a8a`. Author: Claude. Requestor: Albert
Wong. Status: focused and affected suites verified locally on both endpoint
types; the full Software suite, the CI Cluster API job (#675, not on main) and
ADBC validation were not run; human review pending. See [intent](intent.md),
[spec](spec.md) and [plan](plan.md).

## Environment

macOS 26.7.3 on arm64, Go 1.27.4, Docker 29.10.1 with Docker Compose. Image
`redislabs/redis:latest` (`sha256:679d117a…293e6`). One fixture from
`software-setup.sh` with its own Compose project (`adbc883`) and ports (API
29443, database 12000 published as host 12000): Redis 8.8.0, one node, 3
shards, Search, TLS, ACL user and password, noeviction. The client ran on the
macOS host over the Docker published-port route. No timing is claimed.

The fixture served two topologies in turn:

- **OSS Cluster API**, set by hand with the #675 recipe: node `external_addr`
  `["127.0.0.1"]`, `rladmin bind db db:1 endpoint 1:1 policy all-master-shards`,
  then `oss_cluster: true` with `oss_cluster_api_preferred_ip_type: external`.
  Checked before testing: `cluster_enabled:1`; `CLUSTER SLOTS` and
  `CLUSTER SHARDS` give all 16384 slots at `127.0.0.1:12000` (one node, so the
  client sees one node); effective 4x QPF through the management API
  (scaling factor 4, 6 Search workers, `mnp`, 32 connections); noeviction.
  Tests ran with `go test` and the fixture's `build/test.env`; the driver's
  `auto` mode selected the Cluster API client ("failed to connect to Redis
  Cluster" below).
- **Proxy endpoint**, the setup's own: the changes above reverted
  (`oss_cluster: false`, policy `single`, no `external_addr`), then
  `cluster_enabled:0`. Tests ran through `software-setup.sh --exec`, which
  verifies effective 4x QPF and noeviction first.

## Failing first

On unchanged `c5871a8a`, OSS Cluster API:

`go test -count=1 -p 1 -run '^TestSQLRBACSelect$' -v .`

```text
=== RUN   TestSQLRBACSelect/captured_import_payload_is_private
    rbac_integration_test.go:190: reader provisioning failed: I/O: [redis] failed to connect to Redis Cluster: NOPERM this user has no permissions to run the 'cluster|shards' command or its sub-commands
--- FAIL: TestSQLRBACSelect (20.96s)
    --- PASS: TestSQLRBACSelect/captured_import_payload_is_private (0.03s)
```

This is the failure #883 reports. The new unit test
`TestRBACReaderACLClusterTopology`, added alone to an export of `c5871a8a`,
fails: both the SQL RBAC baseline and the `reader-acl` policy lack
`+cluster|shards`, `+cluster|slots` and `+command`. The other new unit tests
call functions that exist only with the change.

With the driver fix alone, the reader connected and `TestSQLRBACSelect` reached
`restricted_reader_transport/stale_directory`, which panicked:
`interface conversion: redis.UniversalClient is *redis.ClusterClient, not
*redis.Client` (`rbac_snapshot_transport_test.go:89`). That subtest and
`lost_global_lock_reply` (`rbac_lock_transport_test.go:53`) had never run on a
cluster; both now clone the store's client with `cloneStoreClient`.

## Results with the change

| Check | Endpoint | Result |
|---|---|---|
| `gofmt -l .`, `go vet ./...` (in `go/`) | none | clean |
| `env -u REDIS_URI go test -count=1 -p 1 ./...` | none | all packages ok |
| `TestSQLRBACSelect` | OSS Cluster API | PASS: all 14 subtests (8 nested), including `restricted_reader_transport`, `lost_global_lock_reply` and the new `legacy_baseline_keeps_its_form` |
| `^TestACL\|^TestPartitionReaderPermissions$\|^TestPrunedPartitionPermissions$\|^TestStatisticsReadOnlyPermissions$` | OSS Cluster API | 20 PASS, 0 skipped |
| `TestSQLRBACSelect` and the ACL set above, one run | proxy | 21 PASS, 0 skipped; `TestSQLRBACSelect` passes all subtests, including `legacy_baseline_keeps_its_form` |

The ACL set covers every test that builds a reader fixture from the policy
(`aclSnapshotRules`).

## Not covered

- The #675 CI job and its `scripts/cluster_api_known_failures.txt` are not on
  main, so the known-failures line can't be removed here (see [plan](plan.md)).
- A multi-node Cluster API topology: this fixture has one node.
- The full Software suite, the Flex fixture, Redis Open Source and ADBC
  validation: the change touches only the RBAC reader ACL string, its
  verification, and test helpers.
- `+asking` during slot migration was not tested (see [intent](intent.md)).
