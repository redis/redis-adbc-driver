# Managed raw RESP decoding: SF 0.1 on EC2

Native benchmarks completed 2026-12-08 UTC (started 2026-12-07).
Status: all native benchmarks, attribution profiles and frozen-source Software checks passed. Implementation: [PR #882](https://github.com/redis/redis-adbc-driver/pull/882),
following merged [#879](https://github.com/redis/redis-adbc-driver/pull/879).

**The measured benefit is reduced allocation traffic, with mixed query timings.**
The final TPC-H Q1 profile allocates **1.853 GB versus 2.202 GB** at baseline
(15.86% fewer bytes), with identical command counts. Native Q1 takes **3.124817
versus 3.211247 seconds**; the entire TPC-H sum is almost unchanged, **30.085390
versus 30.023714 seconds**. This is not evidence that Redis catches up with the
other products or that every query improves. Every regression remains visible.

## Source revisions and the buffer decision

| Condition | Source | Coverage |
|---|---|---|
| Baseline, generic managed replies | `7a076de4420de359162c645771e6be5b275feed6` | SSB 13, TPC-H 22, TPC-DS 99 |
| Owned `RawCmd`, unbuffered experiment | `fe23cbba0f67abc4e0843921af9e96e8096baaf3` | SSB 13, TPC-H 22, TPC-DS 99 |
| Streaming buffer, 1-MiB retention | `0448ced0047a2fd319384c08e3a59ea0efcf6a50` | SSB 13 and TPC-H 22 only |
| Final streaming buffer, 16-MiB retention | `2942f9d2ac614a45517fcff6c04d299628d7cf24` | SSB 13, TPC-H 22, TPC-DS 99 |

All revisions include #870 and keep **`adbc.redis.hash_batch_reads=false`**.
The baseline includes the resolved #879 integration with main. This experiment
changes the managed aggregate reply transport/decoder; no Redis Function, SQL,
numeric tolerance or dependency version changes. Later documentation/test
commits must preserve the final measured production Go sources.

The first raw implementation removed generic maps, but go-redis's `RawCmd`
repeatedly grew a new contiguous frame. Q1's total allocated bytes **increased
11.67%**, from 2.202 to 2.459 GB; its unbuffered native time also increased.
[Full unbuffered results](unbuffered/RESULTS.md),
[all query changes](unbuffered/COMPARISON.md),
[profiles](unbuffered-profiles/REVISION_COMPARISON.md) and the
[integrity audit](unbuffered-audit.json) preserve this negative result.

`RawWriteToCmd` fills a cursor-owned buffer with built-in no-retry behavior.
Valid replies decode once; semantic failures rescan only the owned frame to
recover the cursor for cleanup. All returned strings own their bytes before
reuse. An initial 1-MiB retention bound still discarded ordinary wide pages:
a 6.14-MB synthetic reply naturally grew to 10 MiB capacity. The final bound
retains up to **16 MiB per cursor**, discards larger capacities after decoding,
and releases buffers on Close/error. There is no global buffer pool or global
concurrency guarantee. Four retained cursors can occupy up to 64 MiB.

The [controlled synthetic retention test](microbench/README.md) reduced bytes
per operation by 44.55% for that 10,000-row reply. It is not a Redis or EC2 query
benchmark. The [1-MiB intermediate control](small-buffer/README.md) retains its
35-query coverage and 560 validated outputs; no TPC-DS results were invented
for that condition.

## Native product comparison

Sums of per-query medians in seconds, including complete
Arrow consumption; one warm-up and three unprofiled timed runs per query/engine.
DuckDB 2.0.1, PostgreSQL 18.7 through PostgreSQL ADBC 1.13.0, and ClickHouse
26.11.13.2 returning Arrow.

| Benchmark | Queries per engine | DuckDB | Redis ADBC | PostgreSQL ADBC | ClickHouse Arrow |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13/13 | 0.0704 | 4.0929 | 0.2671 | 0.2425 |
| TPC-H, SF 0.1 | 22/22 | 0.2078 | 30.0854 | 1.1574 | 0.6004 |
| TPC-DS, SF 0.1 | 99/99 | 1.1123 | 98.8975 | 35.4268 | 4.1061 |

| Suite | Baseline Redis | Unbuffered Redis | 1-MiB control Redis | Final Redis |
|---|---:|---:|---:|---:|
| SSB | 4.038664 | 4.130404 | 4.081572 | 4.092894 |
| TPC-H | 30.023714 | 30.498770 | 30.257420 | 30.085390 |
| TPC-DS | 98.163257 | 99.697589 | Not run | 98.897539 |

The final timing sums are 1.34%, 0.21% and 0.75% above baseline for SSB,
TPC-H and TPC-DS respectively; this study establishes no suite-wide speedup.
See [all final query changes](COMPARISON.md).

These are informal query comparisons, not official TPC scores or suite wall
times. Baseline ran first, followed by unbuffered, then the optional 1-MiB
control on SSB/TPC-H, then final. Three timed samples and ordered passes do not
establish statistical significance, universal speedups or equivalence.

## Allocation and remaining work

Q1's final repeated Go profiles allocate **11.41% fewer objects** as well as
15.86% fewer bytes. Commands remain **591,973 per execution** and received RESP
volume remains approximately **177 MB**. This change reduces intermediate
representation costs; it does not reduce native HASH fetches, join work, exact
numeric aggregation or wire volume. Q9's allocation reduction is much smaller.
The remaining row fetch/materialization, tuple grouping and exact arithmetic
buckets remain visible in the saved allocation/CPU top reports.

Profiles use Go Arrow, allocation sampling, CPU profiling, diagnostics and a
separate PING connection. Primary native timings use C Arrow without these
profilers. Profile elapsed values cannot substitute for native query timings.
PING includes network, client scheduling/GC and finite sample counts; it is not
server-only latency or an SLO load test. All per-run counts, errors, percentiles
and regressions remain in the summaries. The [four-query profile comparison](profiles/REVISION_COMPARISON.md) preserves
all measurements. Allocated-byte reductions are 15.86% (Q1), 0.27% (Q9),
1.68% (Q4) and 15.14% (Q76). Median per-run PING p99 increased for Q1/Q9 and
decreased for Q4/Q76; no latency regression is hidden. The
[collection audit](profile-collection-audit.json) verifies 42 unique profiled
executions across all conditions, counting copied baseline summaries only once.

## Fixture, validation and provenance

Three fresh EC2 **m7g.2xlarge**, Linux ARM64, 8-vCPU/32-GiB hosts, one per suite.
Every repeated pass reused the baseline's loaded data on the same host. Only
SF 0.1 was generated/tested. Redis used **Software 8.8.0 RAM**, one active
primary shard and verified active **4x QPF** before and after each native pass:
six Search workers, `mnp` routing, 32 connections, noeviction, verified TLS/RESP3.
Flex was disabled and tables used managed snapshots.

Redis, PostgreSQL and ClickHouse used server CPUs 0–3; clients used CPUs 4–7,
four query workers/threads and an 8-GiB memory limit. Redis had a 16-GiB container
and 4-GiB RAM database; PostgreSQL/ClickHouse had 8-GiB server limits. DuckDB was
embedded in its client. Other database containers stayed resident while engines
executed sequentially. These are explicit resource profiles, not equal cost or
equal memory comparisons. The Linux Redis client shared the server's container
network namespace; no macOS published-port timing is used.

All four executions per engine/query are independently compared as disk-backed
multisets, preserving duplicates and NULLs. Numeric tolerance is relative 1e-7
and absolute 1e-6. Native validation does not assert ordering or exact Arrow
physical types; attribution profiles additionally compare exact typed digests
between revisions. Original/executed SQL, source hashes, six runtime harness
hashes, package versions, worker exit/OOM status, resource limits and native
library/source hashes are retained. All six harness files match across passes.
The existing narrow TPC-DS Q78 reference correction remains recorded in metadata.
See [benchmark SQL attribution](licenses/README.md).

The final frozen-source Software suite runs on a separate three-shard correctness
fixture only after all timing/export work finishes on the SSB host. No measured
query overlaps that fixture. See the [validation/review record](../../../../docs/sdlc/changes/managed-raw-resp/validation.md).
The [native evidence audit](evidence-audit.json) checks **6,432 validated outputs**
across baseline, unbuffered and final passes; the selected intermediate control
adds 560, for **6,992 native validated outputs** in total. The final frozen-source
Linux Software suite passed **1,796 top-level tests**, with **464 capability/opt-in
skips and zero failures**; [postflight proof](software-validation.json) verifies
RAM, three active test shards, active 4x QPF, TLS and RESP3. The benchmark
fixtures separately had one active shard each. Two independent final reviews passed for evidence/provenance and documentation/
reproducibility. [Cleanup](cleanup.json) verifies all three instances terminated,
the temporary security group deleted and no owned root volumes remaining. The
local fixture/network are removed. Estimated EC2 compute is **$0.9368**, excluding
storage, IPv4/network, transfer, credits and billing adjustments. Operational
state, raw profiles, test logs, credentials and Redis Software licenses remain
private. The [publication audit](publication-audit.json) records privacy/link/
source checks. Human maintainer review is outstanding; no merge was performed.

## Reproduce

Use the saved [EC2 controller and configuration guide](../../ec2/README.md).
Create private ownership/configuration state outside the checkout and verify
current company resource-creation policy, approved tags and network settings.
Never publish credentials, Redis Software licenses, infrastructure identifiers,
raw operational logs, execution diagnostics or raw pprof files.

1. Set `driver_revision` to the baseline above; run `runner.py provision`,
   `start`, `status` and `collect` as documented. Require all four products to
   validate each complete suite. Preserve baseline exports before changing source.
2. Profile TPC-H Q1/Q9 and TPC-DS Q4/Q76 with three repeats and labels
   `qN-baseline`. Keep `--hash-batch-reads` unset. Collect each profile before
   starting the next operation on that host.
3. Run `repeat.py rerun --private PRIVATE --revision
   2942f9d2ac614a45517fcff6c04d299628d7cf24 --label retained`; collect into
   `changed`. The controller verifies ownership/QPF, preserves the exact six-file
   harness and reuses loaded data. Profile with host labels `qN-retained` and
   save public folders as `qN-changed`; summary source pins identify the condition.
4. Rebuild reports and audits with the commands below. Different suite hosts may
   run concurrently; same-host export/profile/rerun operations must stay serial.
5. Collect evidence before terminating owned instances, then verify owned root
   volumes and temporary security groups are gone. Keep raw profiles privately.

```sh
python benchmarks/olap-release/comparison_report.py --input "$CHANGED_OUTPUT"
python benchmarks/olap-release/paired_report.py "$BASELINE_OUTPUT" "$CHANGED_OUTPUT" \
  --output "$STUDY_OUTPUT"
python benchmarks/olap-release/ec2/revision_profile_comparison.py "$PROFILE_OUTPUT" \
  --baseline-revision 7a076de4420de359162c645771e6be5b275feed6 \
  --changed-revision 2942f9d2ac614a45517fcff6c04d299628d7cf24
python benchmarks/olap-release/audit_ec2_results.py "$BASELINE_OUTPUT" "$CHANGED_OUTPUT" \
  --revision-profiles "$PROFILE_OUTPUT" --output "$STUDY_OUTPUT/evidence-audit.json"
```

The unbuffered and 1-MiB conditions are historical controls, not prerequisites
for repeating the final baseline/final comparison. Their exact source pins and
coverage above allow optional reconstruction without relabeling old results.
