# Validation

2026-12-04 (US Pacific; the runs were 2026-12-05 04:12–04:20 UTC). See
[intent](intent.md), [spec](spec.md) and [plan](plan.md). These are
correctness checks and command counts, not timings.

## Environment

A macOS 26.7.3 arm64 workstation with Docker Desktop (engine 29.10.1; the VM
has 23.4 GiB) and Go 1.27.4 darwin/arm64. The tests ran on the macOS host and
reached each fixture through a loopback port that Docker published. Two
unrelated containers from other projects ran on the same Docker daemon. Both
fixtures ran `redislabs/redis:latest`, digest
`sha256:679d117a56fc26cf94a394e2c2e619a51235b109254b189ae65f9da499b293e6`
(Software 8.2.6-58), with Redis 8.8.0 databases over TLS. Each had its own
Compose project and ports:

- **RAM**: `software-setup.sh` with `COMPOSE_PROJECT_NAME=adbc-pgstat-ram`,
  `SOFTWARE_API_PORT=19543` and `SOFTWARE_DB_PORT=16479`: three shards on one
  node.
- **Flex**: `flex-setup.sh` with `COMPOSE_PROJECT_NAME=adbc-pgstat-flex`,
  `FLEX_CONTAINER_NAME=adbc-pgstat-flex`, `FLEX_API_PORT=19643` and
  `FLEX_DB_PORT=16579`: one shard, 1 GiB with 256 MiB in RAM.

Both setup scripts' `software_qpf_4x` gates passed. Before any test, the
management API (`GET /v1/bdbs`) showed for each database:

| Field | RAM | Flex |
|---|---|---|
| `status` | active | active |
| `query_performance_factor` | active, scaling factor 4 | active, scaling factor 4 |
| `search["search-workers"]` | 6 | 6 |
| `sched_policy`, `conns` | mnp, 32 | mnp, 32 |
| `eviction_policy` | noeviction | noeviction |
| `bigstore`, `bigstore_version`, `search_on_bigstore` | false, 2, false | true, 2, true |
| `shards_count` | 3 | 1 |
| `tls_mode` | enabled | enabled |

The Flex connection detected Flex mode: the test logs `flex mode: true` there
and `flex mode: false` on RAM.

## Code

| Label | Commit | Contents |
|---|---|---|
| before | `e5e01cdb` | `main` `1b995195` plus the regression tests |
| after | `87da576f` | `e5e01cdb` plus the fix |

Each tree's test binary was built with `go test -c -o build/pgstat/<tree>.test .`
in `go/`.

## Commands

RAM, ordinary harness (the setup script re-verifies the fixture, then sets
`REDIS_URI`, `SSL_CERT_FILE` and `REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed`):

```bash
bash software-setup.sh --exec ./build/pgstat/$tree.test -test.count=1 -test.v -test.run '^TestSQLStatUserTablesVisibleRows$' -test.timeout=10m
```

RAM, snapshot harness (the same dedicated database as `REDIS_SNAPSHOT_URI`,
which the harness flushes):

```bash
bash software-setup.sh --exec sh -c 'REDIS_SNAPSHOT_URI="$REDIS_URI" exec "$@"' sh ./build/pgstat/$tree.test -test.count=1 -test.v -test.run '^TestSnapshotStatUserTablesUnmanagedIndexCount$' -test.timeout=10m
```

Flex: `source build/flex-test.env`, then `REDIS_URI` (ordinary) or
`REDIS_SNAPSHOT_URI` with `REDIS_SNAPSHOT_FLEX=true` (snapshot) set to
`$REDIS_FLEX_URI`, `REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed` after the API
checks above, and the other `REDIS_*` URIs unset; the same test binaries and
flags.

## Regressions

| Test | Fixture | before | after |
|---|---|---|---|
| `TestSQLStatUserTablesVisibleRows` | RAM | fail | pass |
| `TestSQLStatUserTablesVisibleRows` | Flex | fail | pass |
| `TestSnapshotStatUserTablesUnmanagedIndexCount` | RAM | fail | pass |
| `TestSnapshotStatUserTablesUnmanagedIndexCount` | Flex | skip after asserting the refusal | skip after asserting the refusal |

`TestSQLStatUserTablesVisibleRows` before the fix:

- RAM: the empty table and the 30-row baseline matched `count(*)`. Then
  `n_live_tup` was 2 for 32 rows after the second segment, 7 for 25 after the
  DELETE (the newest segment's tombstones), 5 for 25 after the UPDATE, and 25
  for 0 after deleting every row. Every view query sent one FT.AGGREGATE, and
  the overlay count read no HASHes.
- Flex: the first view query failed with `Not Implemented: [redis] Flex mode
  does not support unbounded server pipelines or adopted indexes`.

After the fix it passed in both modes: every `n_live_tup` matched `count(*)`, no
view query sent FT.AGGREGATE, the baseline count sent no HMGET, and the overlay
count did. The fixture check confirmed an overlay of three segments before the
tombstone step.

`TestSnapshotStatUserTablesUnmanagedIndexCount` before the fix on RAM: the
unmanaged table's count was 3, but the two-segment managed table's was 2 (want
4), and the query sent two FT.AGGREGATEs. After it, the counts were 3 and 4 with
one FT.AGGREGATE, the unmanaged table's. In Flex mode the view returns the
existing refusal while the unmanaged table exists, before and after.

## Neighboring tests

The "after" binary also ran the catalog, relation-size and statistics tests
near this code. No other test queries `pg_stat_user_tables`.

Ordinary harness, `-test.run '^(TestSQLPostgresCatalogCompatibility|TestSQLCatalogOIDLifecycle|TestSQLCatalogArrayOperations|TestSQLRelationSizeVisibleRows|TestSQLStatUserTablesVisibleRows|TestSQLEmptyReadsNothing|TestInformationSchemaColumnsPostgresNames|TestPostgresTypeNames|TestStatisticsManagedCountsAndFilters|TestStatisticsSnapshotVisibilityAndLifetime)$'`:

- RAM: 10 pass.
- Flex: 9 pass. `TestSQLCatalogOIDLifecycle` asserts Flex mode's ALTER TABLE
  refusal and skips, as on `main`.

Snapshot harness, `-test.run '^(TestSnapshotStatUserTablesUnmanagedIndexCount|TestSnapshotJoinsViewsDDLAndCatalogs|TestSnapshotFlexMetadataCount|TestSnapshotConcurrentCatalogStatements|TestSnapshotFlexApproximateStatisticsSearchCounts)$'`:

- RAM: 4 pass. `TestSnapshotFlexMetadataCount` skips: it needs
  `REDIS_SNAPSHOT_FLEX=true`.
- Flex: 3 pass. `TestSnapshotStatUserTablesUnmanagedIndexCount` and
  `TestSnapshotConcurrentCatalogStatements` assert Flex refusals (the unmanaged
  count above; ALTER TABLE) and skip.

## Local checks

In `go/`, on `87da576f`:

- `gofmt -l .` printed nothing and `go vet ./...` exited 0.
- `git diff --check 1b995195` was clean.
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI -u REDIS_SNAPSHOT_CLUSTER_URI -u REDIS_FLEX_URI go test -count=1 -p 1 ./...`
  passed: the root package, `benchmarks/upstreamalloc`, `cmd/redis-adbc`,
  `internal/testenv` and `internal/tlstrust` were `ok`; four packages have no
  tests. Its integration tests skipped, as they do without `REDIS_URI`.

No server function changed, so the function inventory was not regenerated.

## Not run

- The full root-package suites in either mode, the RAM CI layout (CI runs it
  on the pull request), the Cluster API snapshot suite and ADBC validation. The
  change touches only `pg_stat_user_tables`, which no other test queries.
- Large tables: the overlay path reads each winning row's identity and deletion
  mark, as `pg_relation_size` reads them, and was exercised only on 32 rows.

## Acceptance

Against the [spec](spec.md#acceptance):

- `TestSQLStatUserTablesVisibleRows` fails before the fix and passes after it
  on RAM and Flex with verified 4x QPF. The RAM undercount reproduced, so both
  modes are fixed.
- `TestSnapshotStatUserTablesUnmanagedIndexCount` keeps the unmanaged index
  count on RAM and asserts the existing Flex refusal.
- `gofmt -l`, `go vet ./...` and the unit-only pass are clean.

## Cleanup

Both fixtures were removed after the runs with `docker compose down --volumes`
in each Compose project (with `--profile flex` for the Flex one), and the test
binaries were deleted.
