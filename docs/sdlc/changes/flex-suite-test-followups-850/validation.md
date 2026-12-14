# Validation

2026-12-04 (US Pacific; the runs were 2026-12-05 04:17–04:37 UTC). See
[intent](intent.md), [spec](spec.md) and [plan](plan.md). These are
correctness checks. The durations below are the rekey test's own logs and
margins, not performance claims.

## Environment

The client was a macOS 26.7.3 arm64 host with Docker Desktop (engine 29.10.1)
and Go 1.27.4. Tests ran on the host and reached each fixture through a
loopback port that Docker published. Both fixtures ran `redislabs/redis:latest`,
digest `sha256:679d117a56fc26cf94a394e2c2e619a51235b109254b189ae65f9da499b293e6`
(Software 8.2.6-58, as in #850), with Redis 8.8.0 databases over TLS. Each had
its own Compose project and ports, and nothing else used it. Other checkouts'
fixtures were running on the same Docker daemon, so local durations are not
comparable with the #850 EC2 hosts.

- **Flex**: `flex-setup.sh`, one shard, 1 GiB with 256 MiB in RAM. The
  management API reported `bigstore_version` 2, `search_on_bigstore`,
  noeviction and TLS. `software_qpf_4x` verified active 4x QPF, 6 Search
  workers, `mnp` and 32 connections.
- **RAM**: `software-setup.sh`, three shards, noeviction, TLS, with the same
  QPF verification. Its runs went through `software-setup.sh --exec`, which
  repeats the checks before running the tests.

The test binaries were built with `go test -c` from `main` `1b995195`
("before") and from this change ("after"):

```bash
./run.test -test.count=1 -test.v -test.run "$focused" -test.timeout=90m
```

`$focused` selected 25 top-level tests: `TestSQLAlterType`,
`TestSQLRekeyKilled`, the 17 `TestACL` tests, and six more that create users
through the management API: `TestPartitionReaderPermissions`,
`TestPrunedPartitionPermissions`,
`TestRetainedPartitionAPIIndependentProcessAndMinimalACL`,
`TestRetainedPartitionIndependentACL`, `TestSQLRBACSelect` and
`TestStatisticsReadOnlyPermissions`. For Flex, `REDIS_URI` named the Flex
database, with `SSL_CERT_FILE`, `REDIS_SOFTWARE_API`, `REDIS_SOFTWARE_CONTAINER`
and `SOFTWARE_ADMIN_PASSWORD` for that fixture, and
`REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed` after setup's noeviction and
QPF checks. `REDIS_FLEX_URI`, `REDIS_SNAPSHOT_URI`,
`REDIS_SNAPSHOT_CLUSTER_URI` and `REDIS_ADMIN_URI` were unset.

## Flex fixture certificate

| Step | `GET /v1/cluster` with `--cacert` | `proxy_cert`, `api_cert` equal the fixture CA |
|---|---|---|
| Fresh fixture from `main`'s script | curl exit 60 (certificate problem) | yes, no |
| Fixed script on that reused fixture | 200 | yes, yes |
| Fixed script again (traced with `bash -x`) | 200; no PUT was sent | yes, yes |
| Fixed script on a fresh fixture | 200 | yes, yes |

## Focused tests

| Fixture, code | Pass | Skip | Fail |
|---|---|---|---|
| Flex, before | 3 (`TestACLReadme`, `TestACLAuditRESP3Entries`, `TestSQLRekeyKilled`) | 2 | 20 |
| Flex, after, fresh fixture | 20 | 5 | 0 |
| RAM, after | 25 | 0 | 0 |

These are top-level results. The Flex "before" failures:

- 19 tests: `the server refuses ACL SETUSER and its management API is not
  configured: Software API GET bdbs: … tls: failed to verify certificate:
  x509: certificate is valid for cluster.local, *.cluster.local, not localhost`.
- `TestSQLAlterType`: `it_at: index attributes "__rowid NUMERIC,
  __adbc_snapshot_deleted NUMERIC, id NUMERIC, id TAG, c TAG, n NUMERIC, n TAG,
  v TAG", want "__rowid NUMERIC, __adbc_snapshot_deleted NUMERIC, id NUMERIC,
  c TAG, n NUMERIC, v TAG"`.

In the Flex "after" run, every ACL test passed or skipped. The five skips each
asserted a Flex-mode refusal first: ALTER TABLE (`TestSQLAlterType` after its
attribute check, `TestACLDriverUser`, `TestSQLRBACSelect`), materialized views
(`TestACLMatviewRetirementOpenRecovery`) and foreign indexes
(`TestACLForeignIndexDiscovery`). `TestSQLRBACSelect` and
`TestACLMatviewRetirementOpenRecovery` skipped the same way in the "before"
run. `TestSQLRBACSelect`'s management client skips certificate verification on
disposable fixtures, so the API certificate never affected it. On RAM,
`TestSQLAlterType` passed all four default-mode attribute expectations, which
this change leaves as they were.

## TestSQLRekeyKilled

Time for the child to reach its boundary, as the test now logs it:

| Run | private_open | private_write | committed |
|---|---|---|---|
| Flex, after | 0.1 s | 0.1 s | 3.6 s |
| RAM, after | 0.1 s | 0 s | 3.4 s |

The committed subtest took 15.4 s in all on the Flex "before" fixture and
10.3 s on the fresh "after" one. The 35.5–44.8 s measured in #850 were on EC2
fixtures that had already run the full suite; this fresh local fixture doesn't
reproduce them.

Two uncommitted experiment builds of the fixed tree checked on Flex that the
boundary wait is a liveness bound. Each read a wait override (10 minutes) and
held the child for 150 s, longer than the 2-minute `snapshotLease`:

- **Hold before publication.** In the committed phase, the child held its
  `publish` control command for 150 s while its workspace was still staging,
  as a slow copy would. It reached its boundary after 2m34.3s, and the subtest
  passed: the work record was committed with the root changed, the target held
  exactly 50,000 rows, the child's work and pin records survived until the
  kill, recovery kept them, and the parent's pinned reader still read all
  50,000 source rows. The parent's checks between the boundary and the kill
  took 0.5 s.
- **Hold at the boundary.** The child held its boundary report for 150 s.
  `private_open` and `private_write` passed after 2m30.1s each: their
  workspaces stayed `staging` with an unexpired lease. `committed` failed with
  `child ran cleanup or lost ownership before the crash`. That hold was after
  publication, where the real test has no wait. The control function's
  `renew` returns 0 for a committed workspace (`snapshot.go`, the `renew`
  branch), so the child's next heartbeat, at most 30 s later, reports the
  lease lost and releases its pin.

So the time before the boundary affects only the wait: the pins and the
staging workspace renew while the processes live. A Flex bound of 3 minutes
covers both #850 failures (above 45 s) with four times the longest
measurement.

The second experiment shows a separate window that this change doesn't
alter. In the committed phase, if the parent's checks between the boundary
and the kill span one of the child's 30 s heartbeat ticks, the check after the
kill fails. Here those checks took 0.5 s. Neither #850 nor these runs failed
that way.

## Static checks

From `go/`: `gofmt -l .` printed nothing, `go vet ./...` passed and
`bash -n flex-setup.sh` passed. The change-record and documentation links
resolve to files and headings in the repository.

## Cleanup

Both fixtures were removed with `docker compose … down -v` under their own
Compose projects after the runs.
