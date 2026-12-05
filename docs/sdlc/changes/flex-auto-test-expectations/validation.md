# Validation

2026-12-04; see [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Environment

The client was a macOS arm64 host: Go 1.27.4, Docker Desktop. It reached each
fixture through its loopback-published Docker port. These are correctness
checks; nothing here was timed. The two fixtures used their own Compose
projects and ports, apart from the shared local Flex cluster, and nothing
else ran on them:

- **Software Flex**: `flex-setup.sh`, with a Compose override that renames the
  container. Software 8.2.6-58, Redis 8.8.0, one shard, 1 GiB with 256 MiB in
  RAM. The management API reported `bigstore_version` 2, `search_on_bigstore`,
  noeviction and TLS. Setup verified active 4x QPF: 6 Search workers, `mnp`,
  32 connections. The API certificate was installed as `software-setup.sh`
  does. `REDIS_URI` named this database, together with `REDIS_SOFTWARE_API`,
  `REDIS_SOFTWARE_CONTAINER` and the admin credentials. No other `REDIS_*`
  variable was set.
- **Software RAM**: `software-setup.sh` (`make redis-up`). Same image, Redis
  8.8.0, three shards, verified 4x QPF. The run used only the variables it
  writes to `build/test.env`.

The selection was the nine tests, plus `TestVisitSelectRowsStreamsPlainScans`,
`TestSQLFlexKeyedSemiJoins` (both use `visitTestPlan`) and
`TestSQLFlexSemiJoinBuildsInnerOnce` (the existing Flex semi-join
regression).

## Before: `main` `dda40c89` on the Flex fixture

| Test | Result |
|---|---|
| `TestSQLSemiJoinWholeBuildByCost` | fail: above the threshold (376 keys, threshold 94), 0 cost builds, `{runs:0 semiJoins:1}` |
| `TestSQLSemiJoinJoinedBodies` | fail: adaptive build `{runs:0 semiJoins:1}` |
| `TestSQLSemiJoinParallelProbes` | fail: `semiJoins` 2 (joined) and 1 (scanned), no probe pages, for both budgets |
| `TestSQLSemiJoinResiduals` | fail: scanned and joined outer, `{runs:0 semiJoins:2}` each |
| `TestSQLSemiJoins` | fail: 2,500 outer keys, `{runs:0 semiJoins:1}` |
| `TestSemiJoinSiblingsShareOneScan/default` | fail: `table "public"."it_sss_l" was created in Flex mode: plain-index tables require adbc.redis.flex=true`; `/flex` passed |
| `TestACLFlexDetection` | fail: `it_acl_fd_driver: connection flex "true", database flex "auto"; want false and auto` |
| `TestACLFlexCapabilityProbe` | pass |
| `TestACLFlexReadOnlyUser` | pass |

The six semi-join failures have the same messages as the Q9 session's run.
All the query results matched. That run failed all three ACL tests, at the
harness's "management API is not configured" check, because it hadn't set
`REDIS_SOFTWARE_API` or `REDIS_SOFTWARE_CONTAINER`. With them set, only
`TestACLFlexDetection` fails.

## After

| Run | Base | Result |
|---|---|---|
| Flex fixture, 12 tests | `dda40c89` + change | 12 pass (all subtests pass) |
| RAM fixture, 12 tests | `dda40c89` + change | 12 pass (all subtests pass) |
| Flex fixture, 12 tests | `46d50b0f` + change | 12 pass (all subtests pass) |
| RAM fixture, 12 tests | `46d50b0f` + change | 12 pass (all subtests pass) |

| Flex fixture, 13 tests | merge of `main` `ad721b72` (`e1bf1fdc`) + caller fix | 13 pass (all subtests pass) |
| RAM fixture, 13 tests | merge of `main` `ad721b72` (`e1bf1fdc`) + caller fix | 13 pass (all subtests pass) |

A last edit restructured `TestSQLSemiJoinWholeBuildByCost`'s `switch` without
changing its checks. That test then passed again on both fixtures.

PR CI's first run failed `go vet`. #826 had added `TestFlexParallelWholeRead`
on `main`, and it still called `visitTestPlan` with the removed `true`
argument. After `main` was merged and its four calls updated, `gofmt -l`
printed nothing, and `go vet ./...` and `go vet -tags driverlib ./pkg` (CI's
gate) both passed. The 13-test runs added `TestFlexParallelWholeRead` and used
recreated fixtures with the same verified settings. The merged
`flex-setup.sh` takes the container name from `FLEX_CONTAINER_NAME` and
refuses containers that another project owns, so the Flex fixture no longer
needed a Compose override.

On RAM every default-mode assertion ran unchanged. `TestACLFlexDetection`
took its expectation from the management API on both fixtures: Flex on the
Flex fixture and default mode on RAM.

## Mutation: the Flex rule removed

In a throwaway build, `semiJoinState`'s `flex` was forced to false, so Flex
mode took the default-mode probe and adaptive paths. The source was restored
straight after the build. On the Flex fixture:

| Test | Flex expectation's report |
|---|---|
| `TestSQLSemiJoinWholeBuildByCost` | above the threshold: 1 cost build |
| `TestSQLSemiJoinJoinedBodies` | `{runs:1 semiJoins:1}` |
| `TestSQLSemiJoinParallelProbes` | 18 (joined) and 8 (scanned) probe batches with either budget; the joined query had 4 parallel probe pages with the 4-worker budget |
| `TestSQLSemiJoinResiduals` | 20 (scanned) and 4 (joined) probe batches |
| `TestSQLSemiJoins` | 10 probe batches |
| `TestSQLFlexSemiJoinBuildsInnerOnce` (unchanged) | 10 probe batches per query |

All six failed, so each new Flex expectation detects the default-mode plan.

## Static and unit checks

- `gofmt -l` printed nothing, and `go vet ./...` passed, on both bases.
- Unit-only pass (`go test -count=1 -p 1 ./...` with no `REDIS_*` variable)
  passed on both bases: every package with tests is `ok`.
- `git diff --check` passed.
- The docs site build and `scripts/check_docs.py` did not run locally: the
  managed network allowlist refuses `files.pythonhosted.org`, so
  `requirements-docs.txt` couldn't be installed. The relative links in these
  four files were checked by hand. The PR's Documentation workflow runs the
  strict build.

## Not run

- The rest of the `REDIS_URI` suite on a Flex database (see the plan's
  remaining work).
- CI's full Software layout. These are test-only changes to nine tests and
  their helpers, and both fixtures ran every changed test.
- Redis Open Source. `aclHarness.searchOnFlex` is false there without an API
  call, and `TestACLFlexDetection`'s expectation is then the old one.
