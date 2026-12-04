# Validation

Date: 2026-12-04. Source base: `17573a06` (`main`). Failing tests: `13cd8f0e`.
Fix: `32c9a664`, test correction `8acaa292`, docs `6165a8dc`, bound test
`1a895f68`. These are the commits as tested, on `17573a06`; rebased onto `main`
at `c17e1155` they are `0a888cca`, `0c54efc4`, `7e7f43e7`, `c149ef68` and
`75732c3a` (see [after the rebase](#after-the-rebase)). Author: Claude.
Requestor: Albert Wong. Status: verified on dedicated EC2 hosts; human review
pending. See [intent](intent.md), [spec](spec.md) and [plan](plan.md).

## Environment

Dedicated, temporary AWS EC2 hosts in us-west-2, terminated after validation:
two `m7i.4xlarge` and one `m7i.2xlarge`, Ubuntu 24.04.5, Docker 29.1.3, Go
1.27.4. Each Software fixture was created by `make -C go redis-up` (image
`redislabs/redis:latest`, `sha256:679d117a…293e6`): Redis 8.8.0, three shards,
RAM, noeviction, TLS, ACL user. Setup succeeds only after it verifies effective
4x QPF (6 Search workers, mnp routing, 32 connections) through the management
API. The Linux client ran on the same host over the Docker published localhost
port. Snapshot-harness runs set `REDIS_SNAPSHOT_URI` to the same disposable
endpoint.

## Focused checks: before and after

Each test ran with `go test -count=1 -v -p 1 -run '^<name>$' .` against the same
fixture, first in a `13cd8f0e` copy (tests only), then in the fixed copy.

- `TestLiveManagedWritesReadLiveTables` (#815): **fails before** at the first
  managed write, `CREATE TABLE s815.t AS SELECT … FROM redis_live.users815:
  … managed writes cannot access live tables`. With the fix, the first run
  reached the final shared-snapshot check and failed there because the test
  itself still held a temporary table, which a shared snapshot refuses (the
  test's error, not the driver's). `8acaa292` drops it first; the test then
  **passes** (1.6 s).
- `TestLiveRebuildSequence` (#816): **fails before** on the second rebuild,
  `CREATE TABLE redis_live.t816__dbt_tmp AS …: Already Exists: … live prefix
  "redis_live:t816__dbt_tmp:" already holds keys`. **Passes after** (0.74 s):
  three rebuilds use three prefixes, only the current table's two HASHes remain,
  TRUNCATE keeps nested and non-HASH keys, mixed TRUNCATE and `CREATE VIEW` in
  `redis_live` name their restrictions, and live INSERT … SELECT, MERGE, DELETE
  and `CREATE TABLE … AS SELECT` read a temporary table.

`go test -run '^TestLiveCreatePrefix$'` (unit) passes locally.

`TestLiveManagedSourceRowBound` (`1a895f68`) lowers the source-row bound to 2:
a live INSERT … SELECT of exactly 2 temporary rows succeeds, and a join of two
temporary tables (3 rows) fails with SQLSTATE 54000 without writing. It passed
on a fresh fixture together with both focused tests (exit 0).

## Related suites

- `-run '^TestLive'` (fixed copy including `8acaa292`): 57 pass, 2 skip, exit 0
  (16.96 s). Skips: `TestLiveHashPartitionProcessHelper` (a subprocess helper)
  and `TestLiveHashPartitionProfile` (opt-in profile).
- `-run '^(TestTemp|TestView|TestTruncate|TestUnmanaged|TestSharedSnapshot|TestSnapshotTemp)'`:
  141 pass, 9 skip, exit 0 (170 s). Skips are subprocess helpers and opt-in
  profiles: `TestSharedSnapshotProcessHelper`, `TestUnmanagedPartitionProcessHelper`,
  `TestUnmanagedAggregateExecutionProfile`, `TestUnmanagedProjectionConcurrencyProfile`,
  `TestUnmanagedProjectionSQLConcurrencyProfile`, `TestUnmanagedPartitionProfile`,
  `TestUnmanagedPerformanceSample`, `TestUnmanagedProjectionSparseProfile` and
  `TestUnmanagedRetrievalProbe`.

## Full suites at `6165a8dc`

The CI shard layout ran from a `git archive` of `6165a8dc`, one shard at a time per
host, each shard on a fresh `make redis-up` fixture:
`bash software-setup.sh --exec python3 ../scripts/ci_go_suites.py run --suite <suite> --shard <n> --shards <3|4> --report build/ci-<suite>.json`,
with `REDIS_PARTITION_SCAN_CAP=2147483648`; snapshot shards also set
`REDIS_SNAPSHOT_URI=$REDIS_URI` and `REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed`
after the setup's policy verification. Snapshot shards 1–3 ran on one host, ordinary
shards 1–2 on another, snapshot and ordinary shard 0 on the third. (The first
loop numbered shards from 1; the script's out-of-range shards exited with
`shard must be in [0, shards)` and ran no tests, and shard 0 was run separately.)

| Suite | Shard | Pass | Skip | Exit |
|---|---|---|---|---|
| snapshot | 0 | 214 | 27 | 0 |
| snapshot | 1 | 216 | 23 | 0 |
| snapshot | 2 | 211 | 29 | 0 |
| snapshot | 3 | 212 | 28 | 0 |
| ordinary | 0 | 550 | 148 | 0 |
| ordinary | 1 | 565 | 152 | 0 |
| ordinary | 2 | 571 | 143 | 0 |

`python3 scripts/ci_go_suites.py verify --reports <the seven reports>`: exit 0,
"ordinary: 2129 unique tests completed, 443 skipped" and "snapshot: 960 unique
tests completed, 107 skipped". No test failed. `TestLiveManagedWritesReadLiveTables`
and `TestLiveRebuildSequence` passed on snapshot shard 1.

Skips are reported, not hidden. Ordinary: 317 need the snapshot fixture and run
on snapshot shards; 37 need the Cluster API fixture (a licensed three-node
cluster, which CI skips too); 13 need a Flex endpoint; 47 opt-in profiles,
probes or samples; 7 subprocess helpers; 22 others that skip by their own
environment gates on this fixture (such as `TestRedisReadOnlyFunctionsOverMaxmemory`,
`TestTimeoutServerPaused` and the `TestSnapshotReaderLeaseModel*` tests).
Snapshot: 37 Cluster API, 42 opt-in profiles, 4 Flex, 3 helpers, 1
snapshot-fixture and 20 of those environment-gated tests. On the snapshot shards
the only skipped live-table test is the opt-in `TestLiveHashPartitionProfile`.

## After the rebase

`main` moved to `c17e1155`, which includes the shared-snapshot discovery change
for #813/#814 (#820). The branch rebased without conflicts. On a fresh tagged EC2
`m7i.4xlarge` with a new `make redis-up` fixture (verified 4x QPF), at the rebased
head, `bash software-setup.sh --exec go test -count=1 -v -p 1 -run
'^(TestLive|TestSharedSnapshot|TestUnmanaged|TestTemp|TestView|TestTruncate|TestSnapshotTemp)' .`
(snapshot URI set): 201 pass, 11 skip, 0 fail, exit 0 (177 s). This includes
`TestLiveManagedWritesReadLiveTables`, `TestLiveRebuildSequence` and
`TestLiveManagedSourceRowBound`. Skips are the subprocess helpers and opt-in
profiles listed above, plus `TestLiveHashPartitionProcessHelper` and
`TestLiveHashPartitionProfile`. `go vet .`, `gofmt -l` and `genfunctions -check`
are clean at the rebased head. The full CI shard layout was not rerun after the
rebase; the pull request's CI runs it.

## Static checks

On the `m7i.2xlarge` host at `6165a8dc`: `gofmt -l .` printed nothing; `go vet
./...` exit 0; `go run ./internal/cmd/genfunctions -check` exit 0 (TRUNCATE
reuses the live DELETE function, so the inventory is unchanged);
`python3 -m unittest discover -s scripts -p test_ci_go_suites.py` OK; unit pass
`env -u REDIS_URI -u REDIS_SNAPSHOT_URI -u REDIS_FLEX_URI go test -count=1 -p 1 ./...`
exit 0 (integration tests skip there by design). `1a895f68` changes only the
bound constant to a variable and adds its test; `go vet .` and `gofmt -l` are
clean locally.

## Limitations

- Redis Flex was not part of these suites; the change does not touch Flex paths.
- Live TRUNCATE was checked on small tables; its batching bound (128 keys per
  pipeline) was not timed on large ones.
- The 100,000-row bound on managed sources of a live write is tested only with
  the bound lowered; reading 100,000 rows into memory was not timed.
- The dbt adapter's functional tests were not run.
