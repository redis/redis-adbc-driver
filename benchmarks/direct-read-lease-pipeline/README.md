# Direct-read lease checks in the row-read pipeline

Date: 2026-12-09. Baseline `51afd10e`; candidate is this change (`2883d9ad`). Round 2 is a separate [three-way comparison](three-way/README.md). [Provenance](provenance.json), [SDLC](../../docs/sdlc/changes/direct-read-lease-pipeline/intent.md), earlier [stage attribution](../point-stage-attribution/README.md).

The change sends the two lease checks around a managed direct row-ID read in the newest segment's `HMGET` pipeline. Every check still reaches Redis, in the same order. A hit in the newest segment drops from 11 to 9 serial round trips. A read that needs a missing-row proof or an older segment drops one round trip, but now validates the lease four times instead of three.

**From a Linux client in the server's network namespace, a single-segment hit's median fell by 0.042 ms (5.6%), with a run-level 95% bootstrap interval of −0.092 to +0.003 ms. Reads that miss the newest segment showed no median change. The oldest-overlay case's p95 rose by 0.28 ms (interval +0.07 to +0.62 ms) in this round, but did not reproduce in [round 2](three-way/README.md) (−0.07 ms over 30 runs, interval −0.36 to +0.24), which also confirmed the hit gain (−0.041 ms, −0.070 to −0.015).** On this same-host route a round trip costs little end to end. The saving should grow with network latency, but that was not measured.

## Results, Linux network namespace

13 runs of each build (3 planned, then 10 in a declared extension), 260 unhooked samples per case and build, same fixture and harness. Δ is candidate minus baseline of the pooled samples; intervals resample whole runs ([interval.csv](interval.csv)).

| Case | Round trips | Lease checks | p50 before → after (ms) | Δp50 (95% interval) | p95 before → after (ms) | Δp95 (95% interval) |
|---|---:|---:|---:|---:|---:|---:|
| single_segment_hit | 11 → 9 | 3 → 3 | 0.749 → 0.706 | −0.042 (−0.092 to +0.003) | 1.110 → 1.117 | +0.007 (−0.246 to +0.276) |
| single_segment_absent | 12 → 11 | 3 → 4 | 0.746 → 0.768 | +0.021 (−0.025 to +0.093) | 1.245 → 1.394 | +0.149 (−0.280 to +0.588) |
| overlay_newest (3 segments) | 11 → 9 | 3 → 3 | 0.838 → 0.833 | −0.004 (−0.058 to +0.052) | 1.469 → 1.402 | −0.066 (−0.322 to +0.261) |
| overlay_oldest (3 segments) | 15 → 14 | 3 → 4 | 0.995 → 0.998 | +0.003 (−0.112 to +0.093) | 1.569 → 1.847 | **+0.278 (+0.068 to +0.617)** |

Run medians varied from 0.6 to 1.0 ms within each build, more than any difference above. The three planned runs alone showed a larger single-segment gain: −0.087 ms (−11%), with every candidate run median below every baseline run median. The ten extension runs showed −0.029 ms. Read the planned result as an overstatement. The oldest-overlay candidate p95 was higher in 11 of 13 runs; round 2 did not reproduce it. Per-run and per-set numbers are in [runs.csv](runs.csv) and [comparison.csv](comparison.csv).

## Where the time went

Hooked stage medians from all Linux attributed samples ([stages.csv](stages.csv)), single-segment hit:

| Stage | Before | After |
|---|---|---|
| Lease checks | 3 round trips, 0.204 ms | 1 round trip, 0.079 ms |
| Row read | `HMGET`, 0.063 ms | `FCALL valid, HMGET, FCALL valid`, 0.082 ms |
| Statement total, hook subtracted | 0.876 ms | 0.774 ms |

The hooked intervals credit the removed round trips with about 0.10 ms, but the unhooked medians moved by only about 0.04 ms. The hook's per-round-trip cost is not fully subtracted, so use the unhooked numbers for latency claims and the hooked ones for attribution.

For the miss cases, the merged second check proves the lease only up to the newest segment's read. The missing-row proof or older-segment read that follows still needs the standalone check, so Redis runs one more lease validation than before. Its server time roughly cancels the saved round trip at the median. This round suggested it widens the tail; round 2 did not reproduce that.

## macOS published port

One run of each build. Single-segment hit 2.159 → 2.043 ms, miss 2.173 → 2.100 ms. Both overlay cases are dominated by the published-port reply delay recorded in [point-valid-isolation](../point-valid-isolation/README.md): newest 22.7 → 14.4 ms, oldest 24.1 → 24.0 ms. Do not read the overlay change as a driver effect.

## Correctness evidence

- Unit tests in `go/snapshot_direct_lease_pipeline_test.go` failed on the baseline and pass on the candidate. They cover the exact batch shape and arguments for ordinary, restricted-reader and reader pins; error order for pre- and post-check expiry, materialized-view SQLSTATE 55000, lost replies, command refusals, row `NOPERM`, local loss and cancellation; the missing-row, older-segment and tombstone paths; and eligibility.
- Unit pass, `make -C go test-software` on a 3-shard 4x QPF fixture, the CI snapshot suite as one shard, and the licensed three-node Cluster API `TestSnapshotCluster*` tests all passed (details in the [plan](../../docs/sdlc/changes/direct-read-lease-pipeline/plan.md)).
- `TestSnapshotClusterManagedStatements` now also reads by row ID across three segments. A throwaway, uncommitted build confirmed that those four reads used the merged pipeline on the Cluster API.

## Interpretation

- The round-trip reduction is deterministic. On this route it is worth about 0.04 ms for a newest-segment hit and nothing measurable otherwise.
- Misses and older-segment hits pay an extra lease validation. [Round 2](three-way/README.md) measured a variant that merges only the first check, which adds no server work: it gave about half the hit gain, with no clear change in any case, so the change keeps both checks merged. Queuing the newest segment's absence proof in the same pipeline would remove the miss's extra round trip instead; it was not implemented.
- After a single-page hit, the final statement check now follows the merged check with no read in between. Whether it could be skipped needs its own proof; it is unchanged here.

## Method

`TestSnapshotPointStageProfile` is unchanged (same source hash as the earlier attribution). It runs complete Go SQL point reads through the connection's reusable execution pool, alternates hooked and unhooked samples, and checks every result's Arrow types and exact rows. Both builds ran from frozen test binaries on one dedicated Software 8.2.6-58 fixture (Redis 8.8.0, one shard, 4 GiB, noeviction, verified active 4x QPF, six Search workers, mnp, 32 connections, TLS), the same configuration as the earlier attribution. Order: Linux baseline, candidate, candidate, baseline, baseline, candidate; then macOS baseline, candidate; then five more Linux A B B A blocks. Host memory was steady throughout.

## Limits

- One laptop fixture through Docker Desktop, one client, a three-row table and 20 unhooked samples per case per run. No throughput, server CPU, Python/ADBC or cross-host network claim.
- The extension was added after seeing the planned runs, which were inconclusive outside the single-segment hit. Both are reported.
- Intervals assume runs are exchangeable within each build. Cases always ran in the same order inside a run.

## Reproduce

Offline, from this directory:

```sh
python3 compare.py comparison
```

`compare.py runs`, `stages` and `interval` regenerate the other CSV files. To rerun, start the fixture as in the earlier [stage attribution](../point-stage-attribution/README.md), build `go test -c` binaries of `51afd10e` and of this change (Linux: `GOOS=linux GOARCH=arm64 CGO_ENABLED=0`), and run `TestSnapshotPointStageProfile` from each in the order above. The test clears its database; never point it at an application database.
