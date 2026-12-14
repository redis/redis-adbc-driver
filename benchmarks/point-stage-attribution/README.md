# Managed point-read stage attribution

Date: 2026-12-09. Source: `780b115d` plus only `go/snapshot_point_stage_profile_test.go`; no production change. [Provenance](provenance.json), [summary](summary.csv), [SDLC](../../docs/sdlc/changes/point-stage-attribution/intent.md).

This diagnostic asked how much of a managed point read is the metadata descriptor lookup chain, to size a possible metadata cache keyed by catalog generation (see [Selective client-side caching](../../docs/redis-feature-opportunities.md)). It labels every client round trip of complete Go SQL point reads with the driver function that issued it.

**The metadata lookup chain is 3 of the 11 serial round trips in a single-segment point read: 0.15–0.22 ms, 17–18% of the median statement (17–21% against the unhooked samples' medians), from a Linux client in the server's network namespace.** Across all four cases and three Linux runs it is 13–20%. From the macOS host through Docker's published port it is 0.74 ms, 25% of a 3.0 ms single-segment read. That is an upper bound for what a descriptor cache could save, and only on a hit: any publication, including background compaction, changes the pinned root.

## Single-segment hit by stage

Medians of 20 attributed samples per run; shares are of the median total with the hook's own bookkeeping subtracted.

| Stage | Driver source | Round trips | Linux netns, 3 runs (ms) | Share | macOS published port (ms) | Share |
|---|---|---:|---:|---:|---:|---:|
| Pin acquire and metadata/pin check | `acquireSnapshotMode`, `validateSnapshotMetadataAndPin` | 2 | 0.13–0.19 | 16% | 0.54 | 18% |
| **Metadata lookup chain** | `resolveSnapshotMetadataRead` (root, bucket, descriptor) | **3** | **0.15–0.22** | **17–18%** | **0.74** | **25%** |
| Segment and index proof | `validateSnapshotSegments` (`FT.INFO`, `ZCARD`) | 1 | 0.10–0.13 | 11–12% | 0.33 | 11% |
| Row read | `fetchSnapshotVisible` (`HMGET`) | 1 | 0.06–0.08 | 6–7% | 0.26 | 9% |
| Lease checks | `snapshotPin.valid` from `checkKeys` (2) and `executeSnapshot` (1) | 3 | 0.17–0.28 | 21–24% | 0.76 | 25% |
| Pin release | `snapshotPin` heartbeat | 1 | 0.07–0.11 | 8–10% | 0.25 | 8% |
| Driver CPU and gaps | parse, plan, Arrow, statement lifecycle | – | 0.11–0.15 | 12–14% | 0.15 | 5% |
| **Total** | | **11** | **0.82–1.18** | | **3.00** | |

An independent `HGETALL` on a known application key took 0.06–0.09 ms on the Linux route and 0.24 ms on the macOS route. It performs none of the managed pin, ownership, visibility or permission work and is not a semantic equivalent.

## Other cases

| Case | Round trips | Linux total (ms) | Linux metadata chain share | macOS total (ms) |
|---|---:|---:|---:|---:|
| single_segment_absent | 12 | 0.81–1.24 | 17–20% | 2.96 |
| overlay_newest (3 segments) | 11 | 0.94–1.01 | 16% | 13.79 |
| overlay_oldest (3 segments) | 15 | 1.06–1.30 | 13–15% | 16.20 |

On the macOS route both overlay cases spend about 11 ms in the first lease check after the three-segment `FT.INFO`/`ZCARD` pipeline. This reproduces the published-port reply delay recorded in [point-valid-isolation](../point-valid-isolation/README.md) and is absent from the Linux route with the same server. Use the Linux route for multi-segment shares.

## Interpretation

- **Descriptor caching:** the chain's three reads depend on one another. If the pinned root matched a cached root, the bucket and value identities would be known in advance, so the remaining presence/reference proofs and the native descriptor `GET` could plausibly join the existing metadata/pin check pipeline. Those checks must still run; this measurement bounds the saving at the chain's 13–20% on the Linux route. It does not show that such a merge is safe or measure it.
- **Plan or parse caching:** all driver CPU together is 0.11–0.15 ms per read on the Linux route. Parsing this statement takes about 2 µs (`BenchmarkStatementRepeatedSQLParse`).
- **Larger costs are not cacheable:** pin acquire/release and lease checks are 6 of 11 round trips, about 45% of a read. The project requires fresh server-side pin, lease and permission checks on every statement; reducing them is a protocol change, not a cache.

## Method

`TestSnapshotPointStageProfile` adds an innermost go-redis hook to the connection's client and to its reusable execution pool's client, so each statement acquires and returns that pool as in production (unlike `TestSnapshotPointProtocolProfile`, which pre-acquires one transport). The hook times each command or pipeline, then records raw program counters; symbolization runs after the statement. Attributed and plain samples alternate. The hook's own time after each interval (about 0.55–0.8 ms per statement) is measured and subtracted. On the Linux route the corrected attributed medians remain 0.00–0.13 ms above the plain medians, so stage shares may be slightly understated and driver CPU overstated by up to that amount. On the macOS route the single-segment cases agree within 0.08 ms; the overlay medians are dominated by the published-port delay (plain `overlay_oldest` 25.5 ms against 16.2 ms attributed). Round trips never overlapped. Every statement was fully fetched and its Arrow types and exact rows checked.

The fixture was a dedicated local Redis Software 8.2.6-58 database (Redis 8.8.0, one shard, 4 GiB, noeviction) with verified active 4x QPF, six Search workers, mnp routing, 32 connections and verified TLS/RESP3. Go 1.27.5, `GOMAXPROCS=4`, telemetry off, production background compaction on its own unhooked pool. Client OS, network route and hashes are in [provenance](provenance.json).

## Limits

- One client, a three-row table, 20 attributed and 20 plain samples per case, cases always in the same order. The first Linux case was slower in some runs. No p95 or throughput claim.
- Hook intervals are client-observed round trips (write, server, network, decode), not server CPU.
- Complete Go SQL path, not Python/ADBC. The [November 14 native matrix](../oltp-query-efficiency/2026-11-14-final/report.md) measured larger end-to-end Python times on another fixture; do not compose ratios with it.
- Local Docker Desktop on macOS; not EC2 or a production deployment.
- `earlier-versions/` keeps two macOS runs from earlier hook versions (see [provenance](provenance.json)). Their totals include hook cost and they are not summarized.

## Reproduce

Summaries, offline:

```sh
python3 benchmarks/point-stage-attribution/summarize.py
```

To rerun, start a dedicated Software fixture with its own Compose project and ports (`SOFTWARE_SHARDS=1 make -C go redis-up`), raise the database to 4 GiB through the management API and re-verify QPF. Then from `go/`, with `build/test.env` sourced and `REDIS_SNAPSHOT_URI` set to that disposable database:

```sh
REDIS_POINT_STAGE_PROFILE=1 REDIS_POINT_STAGE_OUT=stage.json GOMAXPROCS=4 go test -count=1 -p 1 -run '^TestSnapshotPointStageProfile$' -v .
```

For the Linux route, build the test binary with `GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -c` and run it in a container started with `--network container:<fixture container>`, pointing `REDIS_SNAPSHOT_URI` at the database's internal port. The test clears the database and its Search indexes; never run it against an application database.
