# Validation

2026-12-04 UTC, working tree of this change on `main` (`83405912`); see
[intent](intent.md), [spec](spec.md), [plan](plan.md).

## Environment

The test host was one disposable AWS EC2 instance in us-west-2:

- `m7gd.4xlarge`: 16 vCPU, 64 GiB, linux/arm64, Docker storage on local NVMe.
- Ubuntu 24.04.5, Docker 29.1.3, Go 1.27.4.

It was tagged under the company ownership policy when it was created. It ran
from 01:17 to 02:33 UTC, about 1.3 hours at $0.8543 an hour on demand, or
roughly $1.10. It was then terminated, and its security group and volumes were
deleted. The Go tests and gate scripts ran on the host. They reached each
fixture through its loopback-published Docker port, from a Linux client.

Fixtures, each in its own Compose project and ports:

- **Software (RAM)**: `make redis-up` with `redislabs/redis:latest`, which is
  Software 8.2.6-58. The Redis 8.8 database has three shards, TLS and
  noeviction. Setup verified active 4x QPF: 6 Search workers, `mnp`, 32
  connections.
- **Software Flex**: `flex-setup.sh`, same image. Its gate checked
  `bigstore_version` 2, `search_on_bigstore`, noeviction and the same
  effective 4x QPF.
- **Three-node Flex**: three Software nodes on a private Docker subnet, with
  one replicated Flex v2 shard and `proxy_policy` all-nodes.
- **OSS**: `redis:8.6.2`, as standalone TLS (`scripts/start_partition_tls.sh`)
  and as a TLS cluster with three primaries
  (`scripts/start_partition_tls_cluster.sh`).

## Unit and static checks

- Unit-only pass: `env -u REDIS_URI go test -count=1 -p 1 ./...` succeeded for
  every package.
- `gofmt -l` printed nothing. `go vet ./...` passed with no tags, `driverlib`,
  `driverlib,duckdb`, `scanprefetchoff` and `purego`, with `CGO_ENABLED=0`, and for
  linux/amd64. `GOOS=windows go vet` still fails as
  [before](../driver-house-cleaning/validation.md) (`syscall.Getrusage` in a
  profile test). No workflow builds Windows.
- Both changed Python scripts parse. `scripts/check_docs.py` and
  `git diff --check` passed.

## ACL harness on Software

These tests ran on a dev fixture, using only the variables `make redis-up`
writes:

- 20 ACL integration tests;
- `TestSQLRBACSelect`;
- `TestRetainedPartitionIndependentACL`.

All 22 passed with no skips. Afterwards, the management API listed no
leftover users, roles, Redis ACLs or database bindings. The
[CI layout](#ci-layout) run repeated them.

## CI layout

`scripts/ci_go_suites.py` ran four snapshot shards (`-race`, with each
shard's own `REDIS_SNAPSHOT_URI`) and then three ordinary shards. Each shard
had its own fresh Software fixture. At most four fixtures ran at once.

| Suite | Top-level tests | Pass | Skip | Fail | Test time per shard |
|---|---|---|---|---|---|
| Snapshot, 4 shards, `-race` | 957 | 851 | 106 | 0 | 458–561 s |
| Ordinary, 3 shards | 2,122 | 1,682 | 440 | 0 | 321–378 s |

`ci_go_suites.py verify` passed on the seven reports. The ACL and RBAC tests
did not skip on any shard. 23 tests whose names contain `ACL`, or that start
with `TestSQLRBAC`, passed on the ordinary shards, and 17 on the snapshot
shards. The [house-cleaning run](../driver-house-cleaning/validation.md) had
skipped them all.

The run set `REDIS_FUNCTION_OOM_TEST_API` for the ordinary shards; CI does not.
The first ord1 run then failed. `TestRedisReadOnlyFunctionsOverMaxmemory` had
restored the database's `memory_size`, and the API reported the database
active. The shards, however, kept the lowered maxmemory for another 10–20
seconds, and the tests that followed got OOM errors. This was reproduced on the
dev fixture. The test now waits until every primary reports the expected
maxmemory, as [spec](spec.md#other-test-fixes) describes. The rerun of ord1
passed, and verify then passed.

Skips, by reason:

- **Ordinary.**
  - 314 snapshot-suite tests, which the snapshot shards ran.
  - 33 need the Cluster API fixture.
  - 9 need a Flex database; the [Flex gates](#opt-in-gates) ran them.
  - 6 are reader-model cases; their gate ran them.
  - 3 are subprocess helpers.
  - 1 is the pause test, run on OSS.
  - 1 is Unicode conformance.
  - The other 73 are opt-in performance profiles and diagnostics.
- **Snapshot.**
  - 33 need the Cluster API fixture.
  - 6 are reader-model cases.
  - 5 need Flex.
  - 2 are subprocess helpers.
  - 1 is the pause test.
  - 59 are profiles and diagnostics.

## Opt-in gates

| Gate | Fixture | Result |
|---|---|---|
| Full suite, Flex procedure (below) | Software Flex | 1,345 pass, 775 skip, 0 fail; root package 1,618 s |
| `TestFlexLiveSearchCap`, `search-max-search-results` set to 137 | Software Flex | pass; observed 137 |
| `TestFlexServerFailover` | three-node Flex | pass |
| `TestRetainedPartitionAPIControlPolicyAdmission`, `TestPartitionRuntimeCapDiscovery`, `TestRedisReadOnlyFunctionsOverMaxmemory` (CONFIG), `TestTimeoutServerPaused` | OSS standalone | pass |
| `TestRangeReadinessChecksAllPrimaries`, `TestTimeoutServerPaused` | OSS Cluster | pass; the pause test passed twice after its fix |
| `scripts/snapshot_gc_acl.py` | Software | pass, 5 tests |
| `scripts/unmanaged_replace_acl.py` | Software | pass |
| `scripts/snapshot_control_script_software.py` | Software | pass, 2 tests |
| `scripts/snapshot_reader_acl_model.py` | Software | pass, 6 tests, after its fix |
| `scripts/snapshot_acl_scope.py` | Software | pass, both grant forms isolated, after its fix |

The Flex procedure ran the full suite as `./...` with `REDIS_FLEX_URI`,
`REDIS_SNAPSHOT_URI` set to the Flex database, `REDIS_SNAPSHOT_FLEX=true`, the
restart container variables set, and no `REDIS_URI`. Its skips:

- 621 need `REDIS_URI`; the ordinary shards ran them on RAM.
- 31 assert that Flex mode refuses the operation (live tables, ALTER, foreign
  indexes) or does not use a path (sorted index candidates, late projection),
  and then stop.
- 33 need the Cluster API fixture.
- 6 are reader-model cases.
- The rest are profiles and helpers.

Issues #784, #785 and #577, the known Flex failures, did not reproduce on this
fixture. This run alone doesn't show them fixed.

Before their fixes, these were the results:

- The two pause tests failed with the old message, as the
  [spec](spec.md#stale-opt-in-tests) describes.
- `TestRetainedPartitionAPIControlPolicyAdmission` failed to open its
  publisher.
- `snapshot_reader_acl_model.py` reported success while the 6 model tests
  skipped.
- `snapshot_acl_scope.py` failed its own positive control with `NOPERM`.

## PR CI

The first full PR run at `abecc246` had one test failure: `TestAdoptIndexFailure/refresh_false`
on `linux-amd64-software-cluster-go-0`, with "failed private index not
reclaimed: <nil>". The test isn't new, and it passed in the EC2 run above. Its
single reaper step can reclaim an older queued prefix instead of this one; see
[spec](spec.md#other-test-fixes). No Software fixture was available to
reproduce it, so the fix has only PR CI as evidence. Every other job that
didn't pass in both workflows was cancelled at the same time, a minute later,
and not by a push.

## Not run

- **Cluster API snapshot tests**, 33 per suite: `snapshot_software_cluster.py`
  with prepare, test, failover, restart, proxy, and the RDB restart under
  snapshot persistence. The fixture needs three primaries and three replicas,
  six shards in all. The trial license allows four. The only license available
  for this run expired on 2026-11-30, and Software refused it (HTTP 406). They
  need a current license; nothing was substituted.
- `TestUnicodeNormalizationConformance`, which needs the Unicode 16
  `NormalizationTest.txt` downloaded.
- `TestUsageHostedEndpoint`, which needs an external endpoint.
- Opt-in performance profiles and diagnostics, which the
  [intent](intent.md#exclusions) excludes.
- ADBC validation (`make validate`) and the Postgres differential harness. This
  change doesn't touch the driver.
