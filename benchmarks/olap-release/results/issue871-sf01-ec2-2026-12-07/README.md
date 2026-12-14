# Bounded HASH read experiment: SF 0.1 on EC2

Completed 2026-12-07 UTC for [#871](https://github.com/redis/redis-adbc-driver/issues/871).
Implementation/review: [PR #879](https://github.com/redis/redis-adbc-driver/pull/879),
stacked on [#873](https://github.com/redis/redis-adbc-driver/pull/873).

**Keep batching opt-in.** The bounded `FCALL_RO` reader reduced client wire
commands but increased TPC-H/TPC-DS time on these co-located EC2 fixtures.
`adbc.redis.hash_batch_reads=false` remains the public default. This is a
completed evaluation with a usable explicit option, not a recommended default
speedup. See the [driver contract](../../../../docs/hash-batch-reads.md).

All **134 queries on all four engines passed in all three passes**: one warm-up
and three timed complete fetches per query/engine, **6,432 validated outputs**
(2,144 per pass). SSB has 13 queries, TPC-H 22 and the pinned TPC-DS corpus 99.
Only SF 0.1 suites were run. Redis used **Software 8.8.0 RAM with verified active
4x QPF** throughout the recorded pre/post checks.

## Native timings and the default decision

Sums of per-query medians in seconds, not suite wall times or official TPC scores.
The last column is the enabled experiment relative to the fresh baseline.

| Suite | Fresh #870 baseline | #871 batch enabled | Final default, batching off | Enabled time change |
|---|---:|---:|---:|---:|
| SSB | 4.104057 | 4.108644 | 4.103773 | +0.1% |
| TPC-H | 29.742182 | 50.364280 | 29.901217 | +69.3% |
| TPC-DS | 95.144200 | 155.915723 | 95.467364 | +63.9% |

Baseline: `b4e1a0884c43898e6949aa885aafa9d7d197cccf` (already includes #870).
Enabled experiment: `d9ac2c4f90a2f0b0d5482a73490db702855099fe`.
Final default: `be73beb26eb0e19f6de1fb4c1adab35a9f390b79`.
Later changes are test/report support; production Go sources match the measured
final-default revision. GetInfo's linked `v0.1.0` is not a released-tag claim.
All native library hashes and actual source pins are in the suite metadata and
[evidence audit](evidence-audit.json).

TPC-H Q1 increased from **3.175258 to 5.271039 seconds** in the enabled native
experiment. Its warm-up client commands fell **591,970 to 4,853**, but received
RESP bytes stayed near **177 MB** and Go allocation traffic near **2.2 GB**.
Written bytes fell from about **121.8 to 66.8 MB**. The function still performs
one internal HMGET per row; it amortizes command framing and field names rather
than eliminating the row reads or their values.

The [same-binary controls](profiles/COMPARISON.md) explain why command count was
misleading: pipeline dispatch counts were unchanged for all four queries.
Q1 server cgroup CPU rose **15.60 to 24.07 seconds across three profiled runs**,
while client CPU/allocation traffic remained close. Additional server work in
the Lua batching path is consistent with the slower native runs. These measurements
do not identify an exact server stack-level CPU fraction.

Latency results are mixed: the median per-run PING p99 decreased on Q1/Q9/Q4,
but increased on Q76 from **1.409 to 2.683 ms**. The probe uses a separate
connection in the Go process and includes client scheduling/GC and network time.
It drops missed ticks, has a finite sample count, and runs alongside profilers;
it is not server-only command latency or an SLO load test. Every per-run sample
count, error count and percentile is retained. No latency regression is hidden.

4x QPF was active, with six Search workers, `mnp` routing and 32 connections.
[QPF accelerates Redis Search/query processing](https://redis.io/docs/latest/operate/oss_and_stack/stack-with-enterprise/search/query-performance-factor/);
it does not turn the native HMGET loop inside this function into a parallel
Query Engine operator. Reducing response volume, extending the existing raw RESP key decoder to eligible
managed paths, and reducing Go row materialization remain a stronger direction than reducing top-level command count alone.
The [capability assessment](../../../../docs/redis-feature-opportunities.md)
separates unused client features, existing features and platform exclusions.

## Final-default product comparison

DuckDB 2.0.1, PostgreSQL 18.7 through PostgreSQL ADBC 1.13.0, and ClickHouse
26.11.13.2 returning Arrow; complete fetched results, one warm-up/three timed runs.

| Benchmark | Queries per engine | DuckDB | Redis ADBC | PostgreSQL ADBC | ClickHouse Arrow |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13/13 | 0.0745 | 4.1038 | 0.2785 | 0.2596 |
| TPC-H, SF 0.1 | 22/22 | 0.2077 | 29.9012 | 1.1579 | 0.6071 |
| TPC-DS, SF 0.1 | 99/99 | 1.0582 | 95.4674 | 35.1367 | 3.8849 |

See [all final-default query timings](changed/RESULTS.md),
[enabled timings](batch-enabled/RESULTS.md) and [baseline timings](baseline/RESULTS.md).
[Default versus baseline](COMPARISON.md) and
[enabled versus baseline](experiment/COMPARISON.md) preserve every increase,
including small changes in the final-default run. Three ordered passes with
three timed samples are not randomized statistical evidence or equivalence testing.

## Fixture, resources and validation

Three dedicated EC2 **m7g.2xlarge**, Linux ARM64, 8-vCPU/32-GiB hosts, one suite
per host. All passes reused the **same loaded data**; no repeat pass reloaded it.
Source DuckDB/TBL, original/executed SQL, all six runtime harness files, package
versions and saved hardware/server profiles match across passes.

Redis Software, PostgreSQL and ClickHouse used server CPUs 0–3; clients used
CPUs 4–7, four query workers/threads and an 8-GiB client memory limit. Redis had
a 16-GiB container cap and 4-GiB RAM database; PostgreSQL/ClickHouse had 8-GiB
server caps. Each Redis database had one active primary shard. Other database
containers remained resident while engines executed sequentially. DuckDB was
embedded in its client. These are explicit profiles, not equal-cost/equal-memory
comparisons. The Linux client shared the Software container network namespace;
Redis used verified TLS/RESP3, without the macOS published-port route.

Initial live management readback is embedded in each baseline's `metadata.server`;
repeat passes additionally retain fresh `redis-preflight.json`. Every pass also
has an independent postflight readback of RAM, active 4x QPF, six workers,
routing/connections, primary count, noeviction, TLS and RESP3. No proof was relabeled
from another server distribution or setting.

The independent disk-backed validator compares every full output multiset with
duplicates and NULLs preserved, relative numeric tolerance **1e-7**, absolute
**1e-6**. It does not assert output ordering or exact physical Arrow types.
Source preparation/loading and validation stay outside query timing; primary
timed runs are unprofiled. The existing scoped TPC-DS Q78 reference correction
and SSB full-calendar date dimension are unchanged and recorded in metadata/SQL.
These are informal comparisons, not official TPC results.

The four Go controls use one identical compiled test binary, explicit option
false/true and three executions each (**24 profile executions**). All six typed
result multisets match per query; their SQL hashes and row counts match the
native corpus. Go profiles use Go Arrow rather than the native C Arrow allocator.
CPU/4096-byte memory sampling, diagnostics and PING perturb the profile timings;
use native suite reports for primary performance numbers. Raw pprof/logs remain
private; only whitelisted metrics and symbol-level top reports are published.

## Reproduce and inspect

- [EC2 provisioning/rerun/profile guide](../../ec2/README.md), [runner](../../ec2/runner.py), [repeat controller](../../ec2/repeat.py).
- [Paired report generator](../../paired_report.py), [offline evidence audit](../../audit_ec2_results.py).
- [Profile collection](../../ec2/profile_report.py), [profile comparison](../../ec2/profile_comparison.py), [profile metrics](profiles/comparison.json).
- [Change validation/review](../../../../docs/sdlc/changes/bounded-hash-reads-871/validation.md).
- [Cleanup and compute estimate](cleanup.json). Infrastructure IDs, ownership values, credentials and Redis Software licenses are private.
- [Upstream SQL/tool notices](licenses/README.md); these are public open-source notices, not Redis Software license files.

Use the source revisions above and the saved pinned images/dependencies. With the
current controller, collect the fresh baseline, run/collect the enabled revision,
profile Q1/Q9/Q4/Q76 with explicit false/true on that binary, then run/collect the
final-default revision. The profile guide provides all flags and labels. Never
start another export/profile on the same host before collection finishes.

The [#870 results](../issue870-sf01-ec2-2026-12-07/README.md) and
[original four-product comparison](../sf01-ec2-four-databases-2026-12-07/README.md)
remain labeled by their actual sources/settings. No SF 1/SF 10 suites were run
for this study, and no conclusion about those scales follows from these results.
