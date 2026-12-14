# Spec

2026-12-07; see [intent](intent.md), [plan](plan.md) and [validation](validation.md).

## Fixture

`SOFTWARE_OSS_CLUSTER=1` (default `0`) makes `go/software-setup.sh` create
`adbc-test` with `oss_cluster: true`, `oss_cluster_api_preferred_ip_type:
external` and `proxy_policy: all-master-shards`, and set the single node's
`external_addr` to `127.0.0.1` (a name in the test certificate). The Cluster API
advertises the database's own port, so in this mode the database listens on its
published host port: `SOFTWARE_DB_PORT` defaults to 12000, must be within
10000–19999, and `compose.yaml` maps it to `SOFTWARE_BDB_PORT`, the same value.

Setup refuses a reused database whose `oss_cluster` doesn't match the request.
Before it exports the environment it waits until `INFO cluster` reports
`cluster_enabled:1` and `CLUSTER SLOTS` covers all 16,384 slots at
`127.0.0.1:<port>`. The existing QPF, Search worker and shard gates are
unchanged. `build/test.env` exports `REDIS_EXPECT_OSS_CLUSTER` (`0` or `1`),
which the endpoint topology test checks against `cluster_enabled`.

## Test harness

On a Cluster API client, Search commands and WATCH … EXEC go to a node's client
directly, past the cluster client's hooks. Every test that adds a hook to a
driver client now uses `addTestHook`, which also adds it to each current and
newly discovered node client, as `sqlHarness.rawClient` does. `clusterHooked`
keeps a node from running a hook again on commands that came through the cluster
client.

- Test-only multi-key `EXISTS`/`DEL`/`UNLINK`/`TOUCH` calls span slots. On a
  Cluster API endpoint, `perKeyHook` splits them into per-key commands and sums
  the replies, for the snapshot harness's and `rawClient`'s raw clients only.
- Tests that build their own store client use `testStoreClient`, a
  `ClusterClient` when the endpoint reports `cluster_enabled:1`.
- `TestNativeReaderPermissionRefusal` sets the refusing `OnConnect` on both
  client configurations.
- `TestRangeReadinessChecksAllPrimaries` skips when every primary shares the
  coordinator's endpoint, which is true of the one-node fixture.

## CI

`scripts/ci_test_matrix.py --cluster-api` gives `software-oss-cluster` rows for
amd64 and arm64 on non-PR events, and none on pull requests. The coverage job
expands them to 3 ordinary and 4 snapshot shards. `cluster_api_go_tests` and
`cluster_api_snapshots` copy `go_tests` and `snapshots` with
`SOFTWARE_OSS_CLUSTER: "1"` and pass `--known-failures
../scripts/cluster_api_known_failures.txt` to `ci_go_suites.py run`. The
`linux-<arch>-software-oss-cluster` gate requires both and runs `verify
--known-failures` on their reports. The existing jobs and gate are unchanged.

## Known failures

`scripts/cluster_api_known_failures.txt` uses the Flex list's format and rules
(`flex_uri_suite.py`'s `read_known` and leaf rule). With `--known-failures`:

- `run` runs every package even when one fails. It passes the shard only when
  its leaf failures are exactly the listed tests it selected. Another failure, a
  listed test that passes or is skipped, a panic, or a failed package without a
  failed test fails it. The report adds `known_failures`, `leaf_failures` (names
  only) and `panicked`.
- `verify` accepts a failed top-level test only when every failed leaf under it is
  listed, and requires each listed test to fail wherever it ran and to be selected
  by some shard. Without the option, any failure is refused, as before.

The list is empty. During this change it held one driver gap,
`TestSQLRBACSelect`: the SQL RBAC reader/writer ACL profiles lacked the topology
commands a Cluster API client runs (`CLUSTER SHARDS`), so a provisioned user
couldn't connect ([#883](https://github.com/redis/redis-adbc-driver/issues/883)).
[#885](https://github.com/redis/redis-adbc-driver/pull/885) fixed that before this
change merged, so its line was removed while rebasing onto that fix.

## Risks

- 14 more jobs on each nightly, release and manual run.
- One Software node can't show bugs that need several distinct nodes, such as
  MOVED redirects between nodes or per-node Search fan-out.
