# Group-value storage reuse (#887): SF 0.1 on EC2

Started 2026-12-07 America/Los_Angeles (2026-12-08 UTC).
Status: all three native suites, allocation profiles and frozen-source Software checks passed.
All native, profile and supplemental memory validation is complete.
Implementation: [PR #890](https://github.com/redis/redis-adbc-driver/pull/890),
addressing [#887](https://github.com/redis/redis-adbc-driver/issues/887).

The changed typed partial combiner reuses its own group-value storage, copies
keys through the unchanged encoding, then clears all scratch references before
flush, further evaluation or errors. Shared plans and generic tuple/merge
consumers keep their existing owning storage. HASH commands, raw RESP buffers,
SQL, exact arithmetic and group/spill admission are unchanged.

## Frozen source and observed results

- Baseline: `70dd374c9174e76de3f356d6908db49645a7ea27`, main after merged #882
  and #883, including the 16-MiB managed raw RESP cursor buffer.
- Changed: `cdef5bd878c63ee528ab077e6cf6ab6b064bec41`. Later test/report commits
  must preserve these production Go sources. Both use HASH batching disabled.

Fresh TPC-H observations: Redis's sum of medians fell **30.328767 to 29.432196
seconds**; Q1 fell **3.201244 to 3.046979 seconds**. Repeated Q1 Go profiles
allocated **1,853,030,848 to 1,568,602,304 bytes** per execution (about 15.35%
fewer), with the same **591,973 commands**. Object counts fell **41,378,818 to
40,195,070**. Q9's allocated bytes are essentially unchanged and slightly higher;
all regressions remain in the saved records.

This is one ordered baseline-first comparison with three timed samples per
query, not randomized statistical evidence. Other products' timings also vary
between passes, so not all elapsed-time movement can be attributed to this
change. The allocation mechanism is additionally tested in isolation. No
universal speedup, peak-memory reduction or larger-scale performance is claimed.

## Product comparison

All three suites completed. One warm-up and three unprofiled timed complete Arrow
fetches per query/engine. Values are sums of per-query medians in seconds,
not suite wall times or official TPC scores.

| Benchmark | Queries per engine | DuckDB | Redis ADBC | PostgreSQL ADBC | ClickHouse Arrow |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13/13 | 0.0716 | 4.1025 | 0.2705 | 0.2447 |
| TPC-H, SF 0.1 | 22/22 | 0.1972 | 29.4322 | 1.1092 | 0.5813 |
| TPC-DS, SF 0.1 | 99/99 | 1.0867 | 98.3929 | 35.2004 | 4.1143 |

| Suite | Baseline Redis | Changed Redis | Coverage |
|---|---:|---:|---|
| SSB | 4.111612 | 4.102542 | 13 queries, all four engines |
| TPC-H | 30.328767 | 29.432196 | 22 queries, all four engines |
| TPC-DS | 99.347295 | 98.392949 | 99 queries, all four engines |

The observed Redis sums decreased by 0.22% (SSB), 2.96% (TPC-H) and 0.96%
(TPC-DS). See [every query change](COMPARISON.md), including regressions, and
[complete changed timings](changed/RESULTS.md). These ordered measurements do
not establish statistical significance or isolate all timing changes.

DuckDB is 2.0.1, PostgreSQL 18.7 uses PostgreSQL ADBC 1.13.0, and ClickHouse
26.11.13.2 returns Arrow. Source pins and actual installed versions are in each
suite's metadata/environment files. Only SF 0.1 is included; no SF 1/SF 10 runs.

## Why this change and what it excludes

The [preceding raw RESP study](../managed-raw-sf01-ec2-2026-12-07/README.md)
removed generic reply maps but still attributed 15.31% of Q1's sampled allocation
traffic to `tupleAggregatePlan.groupValues`. It appended to a fresh slice on
every input row. This change keeps one combiner-local slice sized to its group
expression count. It introduces no global scratch/pool, and persistent group
representatives/keys never borrow those slots.

The [three-repeat Go microbenchmark](microbench/README.md) saves 480 B/operation
for two keys and 1,120 B for three expressions, with zero-key allocation unchanged.
It includes unchanged row-key encoding and is not a Redis query benchmark.
Generic grouping-set masks, key encoding, evaluator order and error SQLSTATEs
are unchanged. Slice capacity is proportional to group-expression width; this
is not a new global memory or concurrency guarantee.

Join-row representation remains tracked separately in
[#679](https://github.com/redis/redis-adbc-driver/issues/679), HASH transport in
[#871](https://github.com/redis/redis-adbc-driver/issues/871), selective SSB
planning in [#872](https://github.com/redis/redis-adbc-driver/issues/872), and
raw streaming helper allocations in [#888](https://github.com/redis/redis-adbc-driver/issues/888).
None is bundled into this A/B.

## Method and validation

Three fresh EC2 m7g.2xlarge Linux ARM64 hosts, 8 vCPUs/32 GiB, one suite per host.
Both passes reuse the same loaded source fixture. Redis Software 8.8.0 is in
**RAM mode**, one active primary shard, managed snapshot tables, TLS/RESP3 and
active verified **4x QPF** before/after each native pass: six Search workers,
`mnp` routing, 32 connections and noeviction. Flex is disabled.

Servers use CPUs 0–3; clients CPUs 4–7, four query workers/threads and an 8-GiB
memory cap. Redis has a 16-GiB container and 4-GiB RAM database; PostgreSQL and
ClickHouse have 8-GiB server caps. Other server containers remain resident while
engines execute sequentially. Embedded DuckDB and the server products have
explicitly different transport/resource profiles; this is not an equal-cost
comparison. The Linux Redis client shares the server container network namespace.

Each warm-up and timed output is fully consumed and independently compared as
a disk-backed multiset, preserving duplicates/NULLs with relative numeric
tolerance 1e-7 and absolute 1e-6. Native checks do not assert result ordering or
exact Arrow physical types. Original/executed SQL and source/query manifests,
worker return/OOM status, affinity/memory caps, source/library pins, packages and
all six runtime harness hashes are retained. The existing narrow TPC-DS Q78
reference correction remains recorded; no query/tolerance changes were made.

Repeated Go profiles cover Q1/Q9/Q4/Q76, three executions per source. Their exact
typed multiset digests and row counts match in all 24 executions.
Go Arrow/profilers/diagnostics
and a separate 10-ms PING probe perturb those runs; their elapsed values are not
primary native C Arrow timings. PING includes network and client scheduling/GC,
finite samples and dropped ticks, not server-only latency or an SLO load test.
Every per-run count/error/percentile remains available.

All four executions of all 134 queries on all four products passed in both
complete passes: **4,288 independently validated native outputs**, separate
from the **24 attribution-profile executions**. The frozen-source Linux Software
suite passed **1,802 top-level tests**, with **464 capability/opt-in skips and
zero failures**; see [Software proof](software-validation.json) and the
[validation record](../../../../docs/sdlc/changes/group-value-reuse-887/validation.md).
Correctness checks use a separate three-shard Software fixture after all SSB
native timing/export work is complete; no measured query overlaps that fixture.

## Reproduce

Use the saved [EC2 controller/configuration guide](../../ec2/README.md) and
current company creation-tag policy. Keep ownership/configuration state outside
the repository; provide your approved tags, network and management configuration
privately. Host package updates can change; recorded environments define this
study, not a promise of identical timing on future machines.

1. Set the private config's `driver_revision` to baseline `70dd374c9174e76de3f356d6908db49645a7ea27`.
   Run `runner.py provision`, `start`, `status`, `collect`; require all products
   and complete result validation. Export baseline evidence before source changes.
2. Use `repeat.py profile` on TPC-H Q1/Q9 and TPC-DS Q4/Q76, `--repeats 3`, labels
   `qN-baseline`, leaving the optional HASH-batch flag unset. Collect each profile
   with `profile_report.py` before starting the next operation on that host.
3. Run `repeat.py rerun --private PRIVATE --revision cdef5bd878c63ee528ab077e6cf6ab6b064bec41 --label changed`.
   It verifies ownership/QPF, retains the exact runtime harness and reuses loaded
   data. Collect into `changed`, then profile with `qN-changed` labels. Different
   suite hosts may run concurrently; same-host export/profile/rerun stays serial.
4. Run the offline reports/audits below. Preserve failures and every query increase.
5. Collect all evidence, then terminate owned resources and verify root volumes
   and temporary security groups are gone. Keep raw profiles/logs, policy/owner
   records, infrastructure identifiers, credentials and Software licenses private.

```sh
python benchmarks/olap-release/comparison_report.py --input "$CHANGED_OUTPUT"
python benchmarks/olap-release/paired_report.py "$BASELINE_OUTPUT" "$CHANGED_OUTPUT" \
  --output "$STUDY_OUTPUT"
python benchmarks/olap-release/ec2/revision_profile_comparison.py "$PROFILE_OUTPUT" \
  --baseline-revision 70dd374c9174e76de3f356d6908db49645a7ea27 \
  --changed-revision cdef5bd878c63ee528ab077e6cf6ab6b064bec41
python benchmarks/olap-release/audit_ec2_results.py "$BASELINE_OUTPUT" "$CHANGED_OUTPUT" \
  --revision-profiles "$PROFILE_OUTPUT" --output "$STUDY_OUTPUT/evidence-audit.json"
```

## Supplemental memory controls and cleanup

Supplemental controls passed: Q1/Q9/Q4/Q76, three fresh client
processes per source/query, **24 executions separate from native timings and
allocation profiles**. They sample Go HeapAlloc every 10 ms, capture post-fetch
and post-GC heap, process RSS and fresh client-cgroup current/peak memory.
Sampling and forced GC perturb these Go Arrow controls. Sampled heap peaks are
lower bounds and include uncollected garbage; post-GC retained heap includes
fetched results and open handles. Process RSS peaks include startup, and cgroup
peaks include runtime/native memory and charged page cache. These metrics do
not establish lower peak memory from lower allocated-byte traffic.

The [memory audit](memory-controls/audit.json) verifies all 24 exact typed results
against the primary profiles. The [memory report](memory-controls/RESULTS.md)
retains every trial and these medians (MiB, baseline / changed):

| Query | Sampled heap peak | Post-GC heap | Process RSS peak | Fresh cgroup peak |
|---|---:|---:|---:|---:|
| TPC-H Q1 | 97.627 / 92.856 | 4.258 / 4.256 | 178.016 / 172.020 | 112.727 / 107.324 |
| TPC-H Q9 | 683.505 / 693.951 | 4.003 / 3.999 | 805.656 / 820.441 | 741.281 / 754.793 |
| TPC-DS Q4 | 433.374 / 433.267 | 3.993 / 4.028 | 576.531 / 564.691 | 511.688 / 499.242 |
| TPC-DS Q76 | 142.901 / 148.874 | 3.954 / 3.938 | 225.488 / 231.840 | 159.816 / 165.770 |

Memory results are mixed; retained heap is broadly similar, and Q9/Q76 peaks
increase. The first measurement was [rejected](memory-controls/REJECTED_ATTEMPT.md)
for inconsistent cross-source RSS accounting. All 24 controls were rerun using
same-snapshot Linux `VmRSS`/`VmHWM`; `getrusage` maximum RSS is retained separately.
The corrected test SHA-256 is
`759c6444f9bcd840af6256fdf93a50cc287dca669778d2d53238919830690f22`, saved in
support commit `aee53ead`. Production sources still match `cdef5bd8`.

Independent primary and supplemental evidence reviews passed. See the
[native/profile integrity audit](evidence-audit.json), [revision attribution
report](profiles/REVISION_COMPARISON.md), and [publication scan](publication-audit.json).
The [cleanup receipt](cleanup.json) confirms all three instances terminated,
zero owned root volumes remaining, and the temporary security group removed.
Estimated on-demand compute was **$0.7722**, excluding storage, network/IPv4,
transfer and billing adjustments; the receipt records the rate and quote time.
Use the [supplemental reproduction guide](../../ec2/README.md#supplemental-client-memory-controls).
Raw logs/profiles and operational artifacts remain private. Human maintainer
review is outstanding; no merge has been performed.
