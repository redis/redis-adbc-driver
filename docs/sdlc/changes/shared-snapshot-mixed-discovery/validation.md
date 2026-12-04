# Validation

2026-12-04; see [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Fixture

One EC2 `m7i.4xlarge` (us-west-2, Ubuntu 24.04, Go 1.27.4, Docker 29.1.3 with
Compose 2.40). Each fixture is `make -C go redis-up`: Redis Software 8.2.6-58,
Redis 8.8.0, three shards, TLS, named-user auth, Search, and the setup gate's
verified 4x QPF (active scaling factor 4, 6 Search workers, mnp routing, 32
connections). Clients ran on the host and reached the database through its
Docker published port on `127.0.0.1`.

## Before the fix

On the tests-only commit (`65ce3268`):

- `TestSharedSnapshotDiscoveryWithLiveTables` failed at its first bound
  GetObjects: `live tables do not participate in shared read snapshots`.
- `TestSharedSnapshotDescribesUnmanagedTables/registration` and `/foreign`
  failed at bound GetObjects depth `all`: `shared read snapshots is not
  supported for unmanaged tables`.
- A Python reproduction of the issues' steps (native library built with
  `make build`, `adbc_driver_manager` 1.13.0, pyarrow 26.0.1, Python 3.12.3;
  `live_tables=true`, `public.m`, `redis_live.l`, an unmanaged Arrow `create`
  registration `public.u`) failed 4 of 10 checks: bound GetObjects at depths
  `tables` and `all` (live-table refusal), GetObjects `all` filtered to
  `public` and GetTableSchema of `u` (unmanaged refusal).

## After the fix

On `157fac99`:

- The same tests pass, including the added check that the bound view still
  describes an unmanaged registration that another connection dropped, and that
  an unbound lookup no longer finds it.
- The Python reproduction passes all 10 checks. Bound GetObjects lists
  `public.m` and `public.u` and no live table; GetTableSchema returns `u`'s
  registered schema (`id: int64`); GetTableSchema and SELECT on `redis_live.l`
  and SELECT on `u` are still refused with `NOT_IMPLEMENTED`.
- `TestSharedSnapshot*` (one subprocess helper skips by design) and
  `TestLiveIsolationAndManagedTables` pass on one fixture.
- Unit-only pass (`env -u REDIS_URI go test -count=1 -p 1 ./...`), `gofmt -l`
  and `go vet` are clean.

## Review follow-up

An independent review found no blocking issues. Its minor findings added
assertions in `28c91425`: depth-`all` discovery with a foreign key (which looks
up constraint targets in every schema), live schemas listed without tables,
`information_schema.tables` and `.columns`, GetStatistics, and a NotFound status
after release. `b8cdce6c` routes descriptor loads through `store.describeTable`
and fixes the two that still failed. On one fixture:

- On `28c91425`, both `TestSharedSnapshotDescribesUnmanagedTables` subtests
  failed at bound `information_schema.columns`, which returned no rows. With
  that check removed, they failed at bound GetStatistics: `shared read
  snapshots is not supported for unmanaged tables`.
- On `b8cdce6c`, the two discovery tests, `TestStatistics*`,
  `TestSQLInfoSchema*` and `TestLiveIsolationAndManagedTables` pass (9 tests).
- Unit-only pass, `gofmt -l` and `go vet` are clean.

## Complete suite

The CI shard layout: four snapshot shards in parallel, then three ordinary
shards in parallel, each on its own fresh fixture with its own Compose project
and ports, then `scripts/ci_go_suites.py verify`.

- `33380993` (final code, `b8cdce6c` plus records): all seven shards pass
  (snapshot 510-624 s, ordinary 348-436 s, 17.8 min wall). Verify passes:
  ordinary 2129 unique tests completed, 442 skipped; snapshot 960 completed,
  107 skipped (skips are reported explicitly by the CI script).
- `157fac99` (first fix): ordinary shards and snapshot shards 0, 2 and 3 pass.
  Snapshot shard 1 failed `TestSQLPartitionedWorkersTopKAndCleanup` (`spill
  directory leak`): the test checks `os.TempDir()` for leftover aggregate spill
  directories, and the parallel shards shared `/tmp`. Rerun alone with a
  private `TMPDIR` it passes, and verify then passes with the same counts.
  The final run gave each shard a private `TMPDIR`. CI runs shards on separate
  runners, so this is a property of the one-host layout, not of the change.

## Docs

`scripts/prepare_docs.py`, `mkdocs build --strict` and `scripts/check_docs.py`
pass on `33380993` (45 pages). The two
edited pages are not in the published site, so their relative links and the
new `#live-and-unmanaged-tables` anchor were checked separately.
