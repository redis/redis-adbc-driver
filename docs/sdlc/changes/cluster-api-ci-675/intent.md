# Intent

2026-12-07. Requested in a Claude Code session: "work on 675, 677, 679 and 757",
with "use aws ec2 instances if needed". This record covers
[#675](https://github.com/redis/redis-adbc-driver/issues/675), on `main`
`9fd8361d`. See [spec](spec.md), [plan](plan.md) and [validation](validation.md).

## Problem

No CI job runs the Go integration suite against an OSS Cluster API endpoint.
Every `test.yml` fixture is a 3-shard Redis Software database behind its single
proxy endpoint, which reports `cluster_enabled:0`, so the driver and the tests
use a plain client. `ClusterClient` routing, node-direct Search, WATCH … EXEC on
a node and `OnNewNode` hook wiring get no CI coverage. #672 found 15 tests that
failed on every Cluster API endpoint tried but passed in CI.

## Desired outcome

- `make redis-up` can create the Software database with the OSS Cluster API,
  with 4x QPF verified as for the default fixture.
- Nightly, release and manual runs execute the complete ordinary and snapshot
  Go suites on that fixture, on both architectures, with their own gate.
- The tests that fail there because of driver bugs are listed and must keep
  failing until fixed. Test-harness gaps are fixed, not listed.

## Decisions

- The fixture is the issue's option 1: Redis Software with `oss_cluster` on,
  so CI stays on Software with verified 4x QPF. Option 2 (Redis Open Source
  with three TLS primaries) is not added. With one Software node every slot maps
  to one endpoint, so the suite sees a single node client.
- Pull requests don't run these jobs. The issue's other open questions are
  answered by running both architectures on non-PR events, like the existing
  amd64 coverage.

## Exclusions

- The single-endpoint jobs and the Software default are unchanged.
- Driver fixes for listed failures are follow-ups. The only one found, the SQL
  RBAC ACL profiles ([#883](https://github.com/redis/redis-adbc-driver/issues/883)),
  was fixed by [#885](https://github.com/redis/redis-adbc-driver/pull/885) first.
