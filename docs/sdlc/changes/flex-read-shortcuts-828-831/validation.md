# Validation

2026-12-04 (US Pacific; the runs were 2026-12-05 01:54–03:46 UTC). See
[intent](intent.md), [spec](spec.md) and [plan](plan.md). These are
correctness checks and command counts. The only durations reported are
one test's own deadline margins (see [the rekey test](#testsqlrekeykilled)),
which are not performance claims.

## Environment

Seven dedicated EC2 hosts in us-west-2 ran nothing but this validation. Each
was an m7i.4xlarge (16 vCPUs, 64 GiB) with Ubuntu 24.04.5 LTS (kernel
7.0.0-1018-aws), Docker 29.1.3 and Go 1.27.4 linux/amd64. Tests ran on the
host itself, reaching each fixture through a loopback port that Docker
published. Every fixture ran `redislabs/redis:latest`, digest
`sha256:679d117a56fc26cf94a394e2c2e619a51235b109254b189ae65f9da499b293e6`
(Software 8.2.6-58), with Redis 8.8.0 databases over TLS.

- **Flex**: one host for each tree, and later two more for each tree, which
  ran the rest of its full suite and the reruns (see
  [below](#full-root-package-on-flex)). Each host had its own fixture, built
  with `flex-setup.sh`: one shard, 1 GiB with 256 MiB in RAM, noeviction,
  `bigstore_version` 2 and `search_on_bigstore`. `software_qpf_4x` verified 4x
  QPF, and the management API reported `query_performance_factor` active with
  scaling factor 4. The later fixtures also had the management API
  certificate installed, as `software-setup.sh` installs it, and the same
  checks were made through the API before any test ran.
- **RAM**: one host. It had one `software-setup.sh` fixture per CI shard
  (three shards each, noeviction, verified 4x QPF), one for the focused runs
  and one for the rebased tree.

The hosts were terminated after the runs (see [Cleanup](#cleanup)).

## Code

The runs used the branch as it was before its rebase onto `main`, on base
`5984f285`:

| Label | Commit | Contents |
|---|---|---|
| draft tests | `36be49ce` | base plus a first draft of the regression tests |
| before | `90835a73` | base plus the final regression tests |
| after | `6b60bda9` | `90835a73` plus the fixes |

The branch was then rebased onto `main` `5286c39f`, which adds only #843, a
one-line test fix that expects `SUM(bigint)`'s declared `decimal(38, 0)` in
`TestSQLFlexTagKeyMirror` (see [below](#ram-ci-layout)). The rebased tree was
run on RAM too.

## Focused regressions

The focused set was `TestSQLCatalogOIDLifecycle`, `TestSQLEmptyReadsNothing`,
`TestSQLRowValuePushdown`, `TestSQLGroupingSetsPushdown`,
`TestSQLRelationSizeVisibleRows`, `TestSQLEmptyInSetOverlayReadsNothing`,
`TestSQLGroupingSetsReadOnce`, `TestSQLBaselineFilteredScanReadsCandidates`
and the unit test `TestGroupingIndexableFollowsIndexAggregate`, run from a
test binary built with `go test -c`:

```bash
./run.test -test.count=1 -test.v -test.run "$focused" -test.timeout=30m
```

| Fixture | before | after |
|---|---|---|
| Flex | 9 fail | 8 pass; `TestSQLCatalogOIDLifecycle` asserts the ALTER TABLE refusal, then skips |
| RAM | 3 fail: `TestSQLRelationSizeVisibleRows`, `TestSQLEmptyInSetOverlayReadsNothing`, `TestGroupingIndexableFollowsIndexAggregate` | 9 pass |
| RAM, rebased tree, with and without `REDIS_SNAPSHOT_URI` | | 9 pass, and `TestSQLFlexTagKeyMirror` passes |

The Flex "before" row ran the final tests on the base. Its failures match the
issues:

- #828: `pg_relation_size` returns `Not Implemented: [redis] Flex mode does not
  support unbounded server pipelines or adopted indexes`. This happens in
  `TestSQLRelationSizeVisibleRows` and in `TestSQLCatalogOIDLifecycle`.
- #829: empty or NULL-only IN sets read rows. In `TestSQLEmptyReadsNothing`,
  `TestSQLRowValuePushdown` and every case of
  `TestSQLEmptyInSetOverlayReadsNothing`, the reads were `hmget:2` to
  `hmget:6`.
- #830: `TestSQLGroupingSetsPushdown` predicts index aggregation that doesn't
  happen. `TestSQLGroupingSetsReadOnce` reads `ft.search:6 hmget:8` for a
  2-set query and `hmget:21` for CUBE, on 7 rows. The unit test fails on four
  predictions.
- #831: every filtered `it_bfs` query without ORDER BY reads `hmget:2000`, the
  whole baseline, with no FT.SEARCH.

On RAM before the fix, the size after one more row was 161 bytes, below the
22,102 of the first 40 rows: only the newest segment was counted. Three IN
cases still read rows: NOINDEX `plain`, `plain + 1` and the `__rowid` lookup.

## Full root package on Flex

The root package's test binary ran once per tree through `test2json`, as in
the [#838 inventory](../flex-uri-suite-inventory/validation.md#commands), with
`REDIS_URI` set to the Flex database. `REDIS_SNAPSHOT_URI`,
`REDIS_SNAPSHOT_CLUSTER_URI` and `REDIS_FLEX_URI` were unset.
`REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed` was set after the API showed
noeviction and 4x QPF:

```bash
go tool test2json -t -p github.com/adbc-drivers/redis/go ./run.test -test.v=test2json -test.count=1 -test.timeout=180m
```

To finish sooner, each tree's run was split once it was under way. The first
host stopped as it started
`TestSnapshotCompactionCloseReleasesRecoverableJob`. Two more hosts, each with
a fresh fixture of its own, ran the remaining tests in two parts balanced by
CI's recorded timings, using `-test.run '^(…)$'`. Every top-level test has
exactly one final result. A test the stop cut short was counted from the part
that ran it in full.

| Code | Tests | Pass | Skip | Fail |
|---|---|---|---|---|
| before (first part from `36be49ce`, the rest from `90835a73`) | 2,181 | 1,515 | 599 | 67 |
| after (`6b60bda9`) | 2,181 | 1,524 | 600 | 57 |

The failures, by cause:

| Cause | before | after |
|---|---|---|
| The first fixture's management API used Software's own certificate, which `flex-setup.sh` doesn't replace, so ACL tests that create users through the API failed TLS verification | 16 | 16 |
| Search disk refused new indexes (`SEARCH_DISK_CREATION Cannot create disk index: write-buffer budget exceeds Search disk maximum memory`) for about 70 s after `TestSQLExactSumsIssue` dropped its large tables. Connections opened then saw an inconclusive Flex probe and used default mode, whose SORTABLE schema the disk index refuses. `TestHashDiscover` then found tables that earlier failures had left behind | 44 | 36 |
| The issues (`TestSQLEmptyReadsNothing`, `TestGroupingIndexableFollowsIndexAggregate`, `TestSQLCatalogOIDLifecycle`, `TestSQLRowValuePushdown`; the other regressions fell in the window above) | 4 | 0 |
| `TestSQLAlterType`: expects index attributes from before the Flex TAG key mirrors (`id TAG`, `n TAG`); unchanged on `main` | 1 | 1 |
| `TestSQLFlexTagKeyMirror`: the `SUM(bigint)` type that #843 fixes (in the window above for "before") | 0 | 1 |
| `TestSQLTagLongValues`: the upstream indexing failure in the [inventory](../flex-uri-suite-inventory/validation.md) | 1 | 1 |
| `TestSQLWideHashFetchBothAPIs`: the shard stopped answering during the test's INSERT batches, and the node watchdog (`node_wd`) killed it (`Redis 8.8.0 crashed by signal: 11, si_code: 0`, sent by `node_wd`) | 1 | 1 |
| `TestSQLRekeyKilled/committed`: `child never reached native crash boundary` (see below) | 0 | 1 |

Skips in the "after" run: 325 need `REDIS_SNAPSHOT_URI` and 33
`REDIS_SNAPSHOT_CLUSTER_URI`. 138 asserted Flex mode's refusal before
skipping: ALTER TABLE 87, live HASH tables 34, materialized views 11, foreign
indexes 3, CREATE INDEX 2, and unbounded pipelines 1. 8 need `REDIS_FLEX_URI`
or another Flex fixture variable. 6 need the owned Software API lease gate,
and 6 are plans that Flex mode doesn't use. The other 24 are subprocess
helpers and opt-in profiles.

### Reruns

Each tree's failures in its first part were rerun on that tree's own fresh
fixture. These fixtures had the API certificate installed and the same QPF,
noeviction and Flex checks as the others:

- **before**, 65 tests: 51 passed and 3 skipped after asserting a Flex refusal.
  11 failed: the nine focused regressions, `TestSQLAlterType` and
  `TestSQLFlexTagKeyMirror`.
- **after**, 55 tests: 49 passed and 3 skipped as above. 3 failed:
  `TestSQLAlterType`, `TestSQLFlexTagKeyMirror` and `TestSQLRekeyKilled`.

Every certificate and budget-window failure passed on a quiet fixture. Run
alone, `TestSQLWideHashFetchBothAPIs` failed again on both trees.

### TestSQLRekeyKilled

`TestSQLRekeyKilled/committed` failed twice with the "after" code: once in the
full run and once in its rerun, each time with `child never reached native
crash boundary`. The "before" run passed it. The child process runs
`ALTER TABLE … RENAME TO …` with `adbc.redis.rename_rekey` on a 50,000-row
table, and the parent gives it 45 s to publish. The rekey copies rows through
`alterSnapshotTable`'s exact-directory scan (`newSnapshotDeltaScan`), so none
of the changed code runs.

To compare the trees, a debug build of the test logged how long the child
took to reach its boundary. On a timeout, it would also send SIGQUIT to the
child and print its goroutines. Two hosts each ran the whole test from both
trees in turn, on one fixture per host and in opposite orders. "before" was
the "after" tree with the fix commit reversed. All four runs passed:

| Host, order | before | after |
|---|---|---|
| 1, before first | 35.5 s | 36.2 s |
| 2, after first | 39.9 s | 44.8 s |

The committed child takes 35–45 s on this Flex fixture with either tree, so
the 45 s deadline leaves little margin. The two failures exceeded it. This is
recorded as a timing-sensitive test, not as a change in behavior.

## RAM CI layout

The RAM host ran CI's layout of the root module: four snapshot shards (with
`REDIS_SNAPSHOT_URI` set to the shard's own database), then three ordinary
shards. Each shard had its own fixture, Compose project and ports, with
`REDIS_PARTITION_SCAN_CAP=2147483648` and `SSL_CERT_DIR=/etc/ssl/certs`:

```bash
bash software-setup.sh --exec python3 ../scripts/ci_go_suites.py run --suite "$suite" --shard "$k" --shards "$n" --report "build/ci-$suite.json"
```

With the "after" code, five shards passed. Snapshot shard 2 and ordinary
shard 0 each failed one test, `TestSQLFlexTagKeyMirror`:

```text
mirrored fact: got "Y/utf8|2521/int64|124714/decimal(38, 0)", want "Y/utf8|2521/int64|124714/decimal256(76, 0)"
```

This failure was already on the base: #823 declared `SUM(bigint)` as
`decimal(38, 0)` after the test was written, and #843 on `main` corrects the
test. Ordinary shard 0 also left the four tests of its other packages unrun
after the root package failed. After the rebase, those two shards were rerun
from the rebased tree, and both passed. Together with the five "after"
reports, `python3 scripts/ci_go_suites.py verify --reports <dir>` accepted the
set:

```text
ordinary: 2191 unique tests completed, 451 skipped (reported explicitly)
snapshot: 979 unique tests completed, 107 skipped (reported explicitly)
```

Skips, counted as top-level tests:

- Ordinary: 323 need `REDIS_SNAPSHOT_URI`, and the snapshot shards ran them.
  33 need `REDIS_SNAPSHOT_CLUSTER_URI` and 6 the owned Software API lease gate.
  6 need `REDIS_FLEX_URI` (see [Flex](#full-root-package-on-flex)). The rest
  are subprocess helpers and opt-in profiles.
- Snapshot: 33 need `REDIS_SNAPSHOT_CLUSTER_URI` and 6 the lease gate, 4 need
  `REDIS_FLEX_URI`, and the rest are subprocess helpers, opt-in profiles and
  owned-permission fixtures.

The Cluster API snapshot suite (`REDIS_SNAPSHOT_CLUSTER_URI`) was not run.

## Local checks

On the macOS arm64 workstation, on the rebased branch:

- `gofmt -l .` printed nothing and `go vet ./...` exited 0 (in `go/`).
- `git diff --check origin/main...HEAD` was clean.
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI -u REDIS_FLEX_URI go test -count=1 -p 1 ./...`
  passed: the root package, `benchmarks/upstreamalloc`, `cmd/redis-adbc`,
  `internal/testenv` and `internal/tlstrust` were `ok`; four packages have no
  tests. Its integration tests skipped, as they do without `REDIS_URI`.

No server function changed, so the function inventory was not regenerated.

## Acceptance

Against the [spec](spec.md#acceptance):

- The unit test fails before the fix and passes after it.
- On Flex, all nine focused tests fail before the fix. After it, eight pass.
  `TestSQLCatalogOIDLifecycle` gets past its relation sizes, then asserts
  Flex mode's ALTER TABLE refusal and skips, because its rename step needs
  ALTER.
- On RAM, the size and NOINDEX IN-set cases fail before the fix, and all pass
  after it.
- Full Flex suite: one test fails only after the fix, `TestSQLRekeyKilled/committed`.
  It failed twice there. In the comparison above, both trees passed it at
  35–45 s against its 45 s deadline, and its rekey path doesn't run the
  changed code. This is the one exception to "fails no test that passes on
  `main`", and it is recorded as a timing margin rather than a regression.
  Every other failure has the same cause on both trees. The RAM CI layout
  passes.
- `gofmt -l`, `go vet ./...` and the unit-only pass are clean.

## Cleanup

All seven hosts were terminated between 02:56 and 03:46 UTC. They held every
fixture, and their volumes were deleted on termination. The run's own
security group was deleted too, all before the branch was pushed. The hosts
carried the required ownership tags from creation. Together they used 8.0 instance-hours of on-demand
m7i.4xlarge, about $6.50 at $0.8064 an hour, plus well under $1 of gp3
storage. Logs and `test2json` reports were kept outside the repository.
