# Validation

2026-12-03, macOS (darwin/arm64) client, Go 1.27.2 with `GOTOOLCHAIN=auto`
(`go.mod` declares 1.27.4). See [intent](intent.md), [spec](spec.md),
[plan](plan.md).

## Static checks

| Check | Result |
|---|---|
| `gofmt -l go` (excluding `go/build/`) | no output |
| `go vet ./...` with no tags, `driverlib`, `driverlib,duckdb`, `scanprefetchoff`, `purego` | ok (rerun after every deletion) |
| `CGO_ENABLED=0 go vet ./...`; `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go vet ./...` | ok |
| `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...` | ok (after removing `internal/benchproxy`) |
| `go mod tidy -diff` | no diff (after applying tidy: `golang.org/x/sys` became indirect) |
| `deadcode -test ./...` | no output (fixpoint) |
| `go run ./internal/cmd/genfunctions -check` | ok |
| `make -C go build` (c-shared, `driverlib`) | ok |
| `make -C go adbc-cli` | ok |

Pre-existing, not caused by this change: `GOOS=windows go vet ./...` still
fails in the opt-in profile tests `flex_benchmark_profile_test.go` and
`snapshot_append_index_profile_test.go`, because `syscall.Getrusage` is
undefined on Windows (`worker_budget_profile_test.go` is already tagged
`linux || darwin`). No workflow builds or tests Windows.

## Tests

- `cd go && env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`:
  every package `ok`. The final run, after all deletions, covered root,
  `benchmarks/upstreamalloc`, `cmd/redis-adbc`, `internal/testenv` and
  `internal/tlstrust`. `deadcode -test` (also with `driverlib,duckdb`) and
  the unused-identifier pass report nothing.
- Root package with `-v`, before the profile test was deleted: 1055 passed,
  1060 skipped, 0 failed. The skips are integration and opt-in profile
  tests that need `REDIS_URI`, `REDIS_SNAPSHOT_URI` or a profile variable;
  the deleted profile test was one of them.
- `go test -count=1 -tags driverlib ./pkg/`: ok.
- Every test in the files that now hold the moved helpers ran and passed
  (none skipped): `aggregate_spill_test.go` (6), `deferred_dimension_order_test.go`
  (7), `join_star_chunks_test.go` (7), `join_stream_parallel_test.go` (12),
  `scan_prefetch_test.go` (6), `snapshot_flex_budget_test.go` (4),
  `snapshot_flex_candidates_test.go` (10), `worker_budget_test.go` (8),
  `snapshot_open_test.go` (2), `snapshot_test.go` (7).

## Redis Software integration suite

2026-12-04 UTC, commit `b8eea8ff`, on one disposable AWS EC2 host in
us-west-2: `m7i.4xlarge` (16 vCPU, 64 GiB, linux/amd64), Ubuntu 24.04,
Docker 29.1.3, Compose 2.40.3, Go 1.27.4. The host was tagged under the
company ownership policy when it was created. It was terminated after the run,
about 27 minutes after launch, for roughly $0.37 on demand. The Go tests ran on
the host and reached each fixture through its loopback-published Docker port.
The two Docker fixtures on the Mac belong to other checkouts and were not used.

The run used the CI layout from `scripts/ci_go_suites.py`. Four snapshot shards
(`-race`, `REDIS_SNAPSHOT_URI` set to the shard's own fixture) ran first, then
three ordinary shards. Each shard had its own Compose project, ports and fresh
`make redis-up` fixture: `redislabs/redis:latest` (image `679d117a56fc`), a
Redis 8.8.0 database with three shards, TLS and noeviction. Every fixture
passed setup's gate for active 4x QPF (6 Search workers, mnp, 32 connections)
before its tests. At most four fixtures ran at once, 4 vCPU each, as on a CI
runner.

| Suite | Top-level tests | Pass | Skip | Fail | With subtests (pass / skip / fail) | Shard test time |
|---|---|---|---|---|---|---|
| Snapshot, 4 shards, `-race` | 957 | 830 | 127 | 0 | 1,939 / 148 / 0 | 7.7–10.0 min |
| Ordinary, 3 shards | 2,122 | 1,660 | 462 | 0 | 3,731 / 898 / 0 | 3.5–7.8 min |

`python3 scripts/ci_go_suites.py verify` passed on the seven reports. The shards
were complete and disjoint with one plan. All 411 tests that skipped for
`REDIS_SNAPSHOT_URI` on an ordinary shard (themselves or a subtest) were
selected by a snapshot shard. No log contains `FAIL`, `panic:` or
`DATA RACE`.

Skips, by reason:

- Ordinary: 314 need `REDIS_SNAPSHOT_URI` (run by the snapshot shards), 33
  `REDIS_SNAPSHOT_CLUSTER_URI`, 20 ACL management over the data path (Software
  refuses `ACL SETUSER`), 9 a Flex database, 6 the owned Software API
  reader-lease gate, 8 subprocess helpers, 72 opt-in profiles, diagnostics and
  owned-orchestrator gates.
- Snapshot: 33 `REDIS_SNAPSHOT_CLUSTER_URI`, 20 ACL management, 6 reader-lease
  gate, 5 Flex, 4 subprocess helpers, 59 opt-in profiles and gates.

Tests in the files this change touched:

- Passed: `snapshot_import_legacy_integration_test.go` (legacy layout fixture),
  `arrow_layout_inventory_integration_test.go` (`containsTaggedNested`),
  `snapshot_reader_format_integration_test.go` (`openSnapshotCatalog`; on the
  snapshot shard, since it needs `REDIS_SNAPSHOT_URI`),
  `live_ingest_integration_test.go`, `unmanaged_replace_integration_test.go`
  (every test passed on a snapshot shard) and `adopt_integration_test.go`
  (except `TestACLAdopt`, the ACL-management skip above).
- Not run: the 12 tests in `snapshot_operation_integration_test.go`, the only
  callers of the moved `retainSnapshotOperation`. They need
  `REDIS_SNAPSHOT_CLUSTER_URI`, the three-node Cluster API fixture from
  `scripts/snapshot_software_cluster.py`, which needs a private license for
  six replicated shard processes. CI skips them too. The helper moved
  unchanged and compiles in its new file.

## Not run

- Cluster API snapshot tests (`REDIS_SNAPSHOT_CLUSTER_URI`), see above.
- ADBC validation (`make -C go validate`) and the Postgres differential
  harness.
- Flex fixture runs.

After this change merged, [software-acl-rest-harness](../software-acl-rest-harness/validation.md)
ran the skipped ACL tests on Software through its management API, as well as
the Flex suite and the other opt-in correctness gates. The Cluster API tests
are still not run.
