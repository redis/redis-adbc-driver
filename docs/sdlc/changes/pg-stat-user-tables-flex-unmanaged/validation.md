# Validation

2026-12-04 (US Pacific; the runs were 2026-12-05 04:44–04:49 UTC). See
[intent](intent.md), [spec](spec.md) and [plan](plan.md). These are
correctness checks and command counts, not timings.

## Environment

A macOS 26.7.3 arm64 workstation with Docker Desktop (engine 29.10.1; the VM
has 23.4 GiB) and Go 1.27.4 darwin/arm64. The tests ran on the macOS host and
reached each fixture through a loopback port that Docker published. Other
projects' containers ran on the same Docker daemon. Both fixtures ran
`redislabs/redis:latest`, digest
`sha256:679d117a56fc26cf94a394e2c2e619a51235b109254b189ae65f9da499b293e6`
(Software 8.2.6-58), with Redis 8.8.0 databases over TLS. Each had its own
Compose project and ports:

- **RAM**: `software-setup.sh` with `COMPOSE_PROJECT_NAME=adbc-pgstat-um-ram`,
  `SOFTWARE_API_PORT=19553` and `SOFTWARE_DB_PORT=16489`: three shards on one
  node.
- **Flex**: `flex-setup.sh` with `COMPOSE_PROJECT_NAME=adbc-pgstat-um-flex`,
  `FLEX_CONTAINER_NAME=adbc-pgstat-um-flex`, `FLEX_API_PORT=19653` and
  `FLEX_DB_PORT=16589`: one shard, 1 GiB with 256 MiB in RAM.

Both setup scripts' `software_qpf_4x` gates passed. Before any test, the
management API (`GET /v1/bdbs`, and `GET /v1/bdbs/1?fields=...,search` for the
workers) showed for each database:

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

The Flex connection detected Flex mode: the tests log `flex mode: true` there
and `flex mode: false` on RAM.

## Code

| Label | Commit | Contents |
|---|---|---|
| before | `7768a3e2` | `main` `c50b50a8` plus both regression tests |
| after | `0516c523` | `7768a3e2` plus the fix |

`before` was built from `git archive 7768a3e2 go` and `after` from the
worktree, each with `go test -c` in `go/`.

## Commands

RAM, ordinary harness (the setup script re-verifies the fixture, then sets
`REDIS_URI`, `SSL_CERT_FILE` and `REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed`):

```bash
bash software-setup.sh --exec ./build/pgstat-um/$tree.test -test.count=1 -test.v -test.run "$tests" -test.timeout=20m
```

RAM, snapshot harness (the same dedicated database as `REDIS_SNAPSHOT_URI`,
which the harness flushes):

```bash
bash software-setup.sh --exec sh -c 'REDIS_SNAPSHOT_URI="$REDIS_URI" exec "$@"' sh ./build/pgstat-um/$tree.test -test.count=1 -test.v -test.run "$tests" -test.timeout=20m
```

Flex: `source build/flex-test.env`, then `REDIS_URI` (ordinary) or
`REDIS_SNAPSHOT_URI` with `REDIS_SNAPSHOT_FLEX=true` (snapshot) set to
`$REDIS_FLEX_URI`, `REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed` after the API
checks above, and the other `REDIS_*` URIs unset; the same test binaries and
flags. Each run used the sandbox-free shell, which the setup script's key
handling needs.

## Regressions

| Test | Fixture | before | after |
|---|---|---|---|
| `TestSnapshotStatUserTablesUnmanagedIndexCount` | Flex | fail | pass |
| `TestSnapshotStatUserTablesUnmanagedIndexCount` | RAM | pass | pass |
| `TestSQLStatUserTablesFlexTempTable` | Flex | fail | pass |
| `TestSQLStatUserTablesFlexTempTable` | RAM | not run | skip (Flex mode only) |

Before the fix both Flex regressions failed at the view query with
`Not Implemented: [redis] Flex mode does not support unbounded server pipelines
or adopted indexes`. After it, the unmanaged test reported `it_stat_app|3` and
`it_stat_managed|4` and passed its read checks (no FT.AGGREGATE, a SCAN, at
least three FT.SEARCH); the temporary-table test reported 3, matching
`count(*)`, without FT.AGGREGATE. On RAM the unmanaged test passed on both trees
with its one FT.AGGREGATE: RAM's path didn't change.

## Temporary tables on RAM

A throwaway probe (not committed) ran the temporary-table steps on both trees
in both modes, without the Flex-only skip:

- Flex: before, the refusal; after, `n_live_tup` 3 with `hmget:4` and no
  FT.AGGREGATE.
- RAM: `count(*)` was 3, but `n_live_tup` was 1, with one FT.AGGREGATE, before
  and after. That undercount is the [plan's follow-up](plan.md#follow-ups).

## Neighboring tests

The "after" binary also ran the catalog, relation-size and statistics tests
near this code.

Ordinary harness, `-test.run '^(TestSQLStatUserTablesFlexTempTable|TestSQLPostgresCatalogCompatibility|TestSQLCatalogOIDLifecycle|TestSQLCatalogArrayOperations|TestSQLRelationSizeVisibleRows|TestSQLStatUserTablesVisibleRows|TestSQLEmptyReadsNothing|TestInformationSchemaColumnsPostgresNames|TestPostgresTypeNames|TestStatisticsManagedCountsAndFilters|TestStatisticsSnapshotVisibilityAndLifetime)$'`:

- RAM: 10 pass; `TestSQLStatUserTablesFlexTempTable` skips (Flex mode only).
- Flex: 10 pass; `TestSQLCatalogOIDLifecycle` asserts Flex mode's ALTER TABLE
  refusal and skips, as on `main`.

Snapshot harness, `-test.run '^(TestSnapshotStatUserTablesUnmanagedIndexCount|TestSnapshotJoinsViewsDDLAndCatalogs|TestSnapshotFlexMetadataCount|TestSnapshotConcurrentCatalogStatements|TestSnapshotFlexApproximateStatisticsSearchCounts)$'`:

- RAM: 4 pass. `TestSnapshotFlexMetadataCount` skips: it needs
  `REDIS_SNAPSHOT_FLEX=true`.
- Flex: 4 pass. `TestSnapshotConcurrentCatalogStatements` asserts Flex mode's
  ALTER TABLE refusal and skips, as on `main`.

## Local checks

In `go/`, on `0516c523`:

- `gofmt -l .` printed nothing and `go vet ./...` exited 0.
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI -u REDIS_SNAPSHOT_CLUSTER_URI -u REDIS_FLEX_URI go test -count=1 -p 1 ./...`
  passed: the root package, `benchmarks/upstreamalloc`, `cmd/redis-adbc`,
  `internal/testenv` and `internal/tlstrust` were `ok`; four packages have no
  tests. Its integration tests skipped, as they do without `REDIS_URI`.

No server function changed, so the function inventory was not regenerated.

## Not run

- The full root-package suites in either mode, the RAM CI layout (CI runs it
  on the pull request), the Cluster API snapshot suite and ADBC validation. The
  change touches only `pg_stat_user_tables`'s Flex counts.
- Unmanaged foreign discovery (`redis_foreign`) in Flex mode: it reaches the
  same `flexUnmanagedScan`, but no test queried the view with one.
- Large unmanaged collections: each view query scans every source key and reads
  each member HASH, as `count(*)` does; exercised only on three HASHes.

## Acceptance

Against the [spec](spec.md#acceptance):

- `TestSnapshotStatUserTablesUnmanagedIndexCount` fails before the fix and
  passes after it in Flex mode with verified 4x QPF, and passes on RAM.
- `TestSQLStatUserTablesFlexTempTable` fails before the fix and passes after it
  in Flex mode.
- `TestSQLStatUserTablesVisibleRows` and the neighboring tests pass in both
  modes.
- `gofmt -l`, `go vet ./...` and the unit-only pass are clean.

## Cleanup

Both fixtures were removed after the runs with `docker compose down --volumes`
in each Compose project (with `--profile flex` for the Flex one), and the test
binaries were deleted.
