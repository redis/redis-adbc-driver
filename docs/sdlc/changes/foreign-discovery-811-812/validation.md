# Validation

Date: 2026-12-04. Source base: `ad721b72` (`main`). Driver code as tested:
`0c17e304`. Later commits change only the concurrent-probe regression test
(`e2faf086`), the Python option list (`982ee599`) and this record. Author: Claude.
Requestor: Albert Wong. Status: verified on dedicated EC2 hosts; human review
pending. See [intent](intent.md), [spec](spec.md) and [plan](plan.md).

## Environment

Two dedicated, temporary AWS EC2 `m7i.4xlarge` hosts in us-west-2 (16 vCPU,
64 GiB; Ubuntu 24.04.5, Docker 29.1.3 with Compose v2, Go 1.27.4), terminated
after validation. Image `redislabs/redis:latest` (`sha256:679d117a…b293e6`).

- Software fixtures came from `make -C go redis-up`: Redis 8.8.0, three shards,
  TLS, RESP3 and an ACL user. Setup, and every `software-setup.sh --exec` run,
  verifies effective 4x QPF (6 Search workers, mnp routing, 32 connections)
  before running anything.
- The Flex fixture came from `./flex-setup.sh`: Flex v2 with
  `search_on_bigstore`, with the same 4x QPF gate.
- The Linux client ran on the same host over the published localhost ports
  (Docker's userland proxy), not inside the server's network namespace.

Checkouts: `after` is this branch. `main` is `ad721b72` plus this branch's
`go/foreign_discovery_regression_integration_test.go`, which uses only options
that exist on `main`.

## Before the fix (`main` with the regression tests)

`go test -count=1 -v -p 1 -run '^TestForeignDiscovery(SkipsFlexProbeIndexes|SkipsVanishedIndexes|DuringConcurrentFlexProbes|LeavesOtherModeRegistrations)$' .`
failed every regression, as the issues describe:

- `TestForeignDiscoverySkipsFlexProbeIndexes` (both modes): discovery
  registered the probe:
  `redis_foreign tables "adbc:flex-probe:<uuid> adbc:flex-probe:app app_idx"`.
- `TestForeignDiscoverySkipsVanishedIndexes` (all six subtests):
  - index dropped before `FT.INFO`: `Not Found: table "redis_foreign"."gone_idx" does not exist (42P01)`;
  - dropped before the sample: `I/O: failed to sample foreign index keys: SEARCH_INDEX_NOT_FOUND Index not found: gone_idx`;
  - dropped before refresh: 42P01.
- `TestForeignDiscoveryLeavesOtherModeRegistrations`: the unmanaged open failed
  with `Invalid State: foreign table ownership mode differs; explicitly DROP its
  registration before changing modes`.
- `TestForeignDiscoveryDuringConcurrentFlexProbes` (bounded version, `-count=3`):
  failed in all three runs. Each run had about 1,770 probing opens and 280–290
  successful foreign-index opens, with 15, 12 and 19 failures. Every failure was
  a discovery failure:
  - 13, 10 and 17 opens failed with
    `Not Found: table "redis_foreign"."adbc:flex-probe:<uuid>" does not exist (42P01)`;
  - 2 per run failed with
    `snapshot catalog changed concurrently; retry the statement (40001)`.

## After the fix

`TestForeignDiscoveryDuringConcurrentFlexProbes` (`-count=3`, on the same
fixture right after the `main` runs): passed in all three runs. Each run had
300 of 300 foreign-index opens beside about 1,740 probing opens, with zero
failures. TIME_WAIT sockets on the host went from 20 before the six runs to
7,091 after the `main` runs and 14,107 after these, about 2,350 per run.

`go test -count=1 -v -p 1 -run '^TestForeignDiscovery' .` on Software: all eight
tests and their subtests pass. This covers the four regressions plus
`TestForeignDiscoveryReference` (both modes), `TestForeignDiscoveryReferenceOtherMode`,
`TestForeignDiscoveryExisting` and `TestForeignDiscoveryConnectionOption`.
An earlier run of the same command, made with the concurrent test's first
version, passed everything except that test, which failed with connection
resets (next section).

## The concurrent test's first version

The first version ran its loops for 20 s: about 16,000 probing opens and 2,800
foreign-index opens per run. It reproduced the bug on `main` (42P01 for probe
tables and 40001 among its failures). After the fix it still failed, but with
`read: connection reset by peer` at connect. The following `-count` runs then
failed in harness setup the same way.

Cause: the fixtures are reached through Docker's `docker-proxy`. Its leg to the
container is not loopback, so `tcp_tw_reuse=2` does not apply, and each proxied
connection holds an ephemeral port (32768–60999) in TIME_WAIT for 60 s. That
allows roughly 470 new connections per second host-wide, and the 20 s loop opens
several connections per driver open. The resets came from the client host, not
from discovery.

The loops now count opens: 3 × 100 foreign-index opens, with six probing loops
running until those finish. Failures are reported by kind, so a reset can no
longer hide among discovery failures. Assertions are unchanged. The first-pass
snapshot shards had started on the same host; they were stopped and rerun from
scratch with the bounded test. CI runs each shard on its own runner, but a later
test in the same shard would have been exposed the same way.

## Suites

- Unit and static checks:
  - `gofmt -l .`: no output.
  - `go vet ./...`: exit 0.
  - `go run ./internal/cmd/genfunctions -check`: exit 0.
  - `env -u REDIS_URI -u REDIS_SNAPSHOT_URI -u REDIS_FLEX_URI go test -count=1 -p 1 ./...`:
    all five packages pass.
  - `go test ./ -run 'TestDriverIndexName|TestParseForeignDiscovery|TestForeignReferences'`
    passes locally on macOS too.
- Related Software subset,
  `-run '^(TestUnmanaged|TestSnapshotImport|TestSnapshotCompat|TestPgCatalog|TestTextEncoding|TestPartitionOwnership|TestPartitionRetained|TestSnapshotOperation|TestFlex|TestForeign|TestAdopt)'`:
  - 234 tests pass.
  - The only failure is the first version of the concurrent test, failing with
    connection resets as described above.
  - 22 skips, all opt-in:
    - 13 `TestFlex*` that need `REDIS_FLEX_URI` or caller-owned restart and
      failover containers;
    - 8 profiles or experiments (`TestUnmanaged*Profile`,
      `TestUnmanagedPerformanceSample`, `TestUnmanagedRetrievalProbe`);
    - the `TestUnmanagedPartitionProcessHelper` subprocess helper.
- Flex fixture (`REDIS_SNAPSHOT_URI=$REDIS_FLEX_URI REDIS_SNAPSHOT_FLEX=true`),
  `-run '^(TestForeignDiscovery|TestFlexUnmanaged|TestFlexAutoDetect|TestFlexMode|TestUnmanagedLiveSourceWrites)'`:
  exit 0. Unmanaged discovery, reference and existing modes pass on Flex.
  Skips:
  - managed subtests: Flex mode refuses managed foreign copies;
  - `TestForeignDiscoveryReferenceOtherMode` and
    `TestForeignDiscoveryLeavesOtherModeRegistrations`: they need a managed copy;
  - `TestForeignDiscoveryDuringConcurrentFlexProbes`: Search on Flex refuses the
    probe's SORTABLE field, so no probe index ever exists;
  - `TestFlexAutoDetectOnRAM`: it needs a RAM database.
- CI layout (`scripts/ci_go_suites.py run`): each shard ran on its own checkout
  copy, with its own Compose project, ports, `TMPDIR` and fresh
  `make -C go redis-up` fixture.
  - The four snapshot shards (0–3) ran in parallel on one host, with the bounded
    concurrent test. 222, 214, 212 and 219 tests passed; 0 failed.
  - The three ordinary shards (0–2) ran in parallel on the other host. 560, 576
    and 581 tests passed; 0 failed. They ran `0c17e304`; the later test change
    affects only a snapshot-harness test.
  - `ci_go_suites.py verify`: exit 0. Ordinary: 2,168 unique tests completed,
    451 skipped. Snapshot: 974 unique tests completed, 107 skipped. Every skip
    is reported explicitly. Reasons:
    - another fixture: 323 ordinary tests need `REDIS_SNAPSHOT_URI` (they run
      in the snapshot suite); 66 need the licensed Cluster API fixture
      (`REDIS_SNAPSHOT_CLUSTER_URI`); Flex tests need `REDIS_FLEX_URI`;
    - 12 need the owned Software API reader-lease model gate;
    - the rest are opt-in profiles and experiments, and subprocess helpers.
- Documentation:
  `python scripts/prepare_docs.py && python -m mkdocs build --strict && python scripts/check_docs.py`
  (uv, Python 3.14): exit 0, "Verified 45 HTML pages, local links/assets,
  canonicals, sitemap, search, and publication scope".

## Limitations

- The concurrent test shows the race on `main` statistically, not
  deterministically. The vanished-index tests reproduce each listing-to-read
  window deterministically with a command hook.
- The Cluster API (`TestSnapshotCluster*`) needs a licensed three-node fixture.
  CI skips it too.
- macOS and Docker Desktop were not exercised against a live server.
- The DuckDB extension's own regression check is outside this repository.
