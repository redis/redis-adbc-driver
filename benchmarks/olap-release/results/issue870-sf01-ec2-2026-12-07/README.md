# Exact partial aggregation: paired SF 0.1 EC2 runs

Completed 2026-12-07 UTC for [#870](https://github.com/redis/redis-adbc-driver/issues/870).
Implementation and review: [PR #873](https://github.com/redis/redis-adbc-driver/pull/873),
stacked on the original comparison harness in [#869](https://github.com/redis/redis-adbc-driver/pull/869).

All **134 queries on four engines passed in both runs**: one warm-up and three
timed complete fetches per query/engine, **4,288 validated outputs** across the
pair (2,144 per run). Only SF 0.1 was generated/tested; no SF 1/SF 10 runs.
Redis used **Redis Software RAM with verified active 4x QPF**.

## What improved

Times are sums of per-query medians in seconds, not suite wall times.

| Suite | Queries | Frozen Redis | Changed Redis | Observed change |
|---|---:|---:|---:|---|
| SSB | 13 | 3.995168 | 4.004609 | +0.24%; essentially unchanged |
| TPC-H | 22 | 33.647319 | 30.095790 | 10.6% less time; 1.12x speedup |
| TPC-DS | 99 | 98.168688 | 98.204792 | +0.04%; essentially unchanged |

The frozen driver is `4a641e2f6c42399db0e828330508bca47752e2bd`; the changed
driver is `4a0b6be5a26df2d6371bf9ce88aeb82aa1df62bc`. GetInfo's v0.1.0 is a linked
build version, not a released-tag claim. Per-suite native library hashes are in
[evidence-audit.json](evidence-audit.json) and every worker record.

TPC-H Q1 is the clearest improvement: **6.101284 to 3.205585 seconds (1.90x)**.
Its instrumented warm-up allocated **6.38 to 2.19 GB**, about **65.7% less**.
The aggregate path handed **40 combined partial states** to the spill/merge
instead of **591,856 per-row states**, representing the same 591,856 source rows
and four final rows. Redis command counts stayed at **591,970**, with about
177.1 MB received in both cases. This is a client aggregation/allocation
optimization, not reduced HASH transport. Q18 also improved from 3.346228 to
2.720186 seconds; most queries did not materially change.

The implementation keeps bounded exact typed group state, reuses projected
positional inputs where the existing scan proof permits, shares pure numeric
expression evaluation within each row, and encodes partials only on flush.
It retains exact decimal scales/sums, NULL counts, the existing external merge,
snapshot visibility, cancellation and deterministic error handling. HASH reads,
SQL and validator tolerances are unchanged. Flex retains its existing path.

This does **not** close the product performance gap. Broad reads, RESP parsing,
row maps on other paths and client-side relational work remain. Follow-ups:
[#871](https://github.com/redis/redis-adbc-driver/issues/871),
[#872](https://github.com/redis/redis-adbc-driver/issues/872), and existing
join representation work [#679](https://github.com/redis/redis-adbc-driver/issues/679).

## Complete product comparisons and regressions

- [Frozen four-engine results](baseline/RESULTS.md) and [summary](baseline/summary.json).
- [Changed four-engine results](changed/RESULTS.md) and [summary](changed/summary.json).
- [Every before/after Redis query](COMPARISON.md) and [machine-readable comparison](comparison.json).
- [Public evidence audit](evidence-audit.json): all outputs, resource observations,
  source/query hashes, native-library identity and Software proofs checked.

No per-query increases were removed from the report. The largest absolute
increases were TPC-H Q22 (+54 ms), TPC-DS Q48 (+28 ms), and SSB Q3.1 (+7 ms).
These are observed changes from one baseline-first pair with three timed samples
per query, not established causal regressions or statistical significance.

## Same loaded data and explicit resource profiles

Three dedicated EC2 **m7g.2xlarge** hosts, one suite per host, ran both revisions
sequentially against the **same loaded fixture**. The collection/report checks
matching source DuckDB/TBL hashes, original/translated SQL hashes, host profiles,
images, package versions and all six runtime harness source hashes. No data was
reloaded for the changed pass. Independent hosts could advance separately after
their own baseline collection.

Both passes used servers on CPUs 0-3, clients on CPUs 4-7 with an observed 8 GiB
client cgroup limit, four DuckDB threads and GOMAXPROCS=4, and the Linux Software server
network namespace. Redis had a 16 GiB container/4 GiB database, one primary,
six Search workers, mnp routing, 32 connections and noeviction. PostgreSQL and
ClickHouse each had an 8 GiB container. Native DuckDB was embedded in the client;
this is not an equal-cost or optimally tuned product comparison.

Redis used authenticated RESP3 and verified TLS. PostgreSQL executed SQL through
PostgreSQL ADBC 1.13.0 over its native wire protocol, with COPY-to-Arrow result
transfer; ClickHouse returned Arrow over local HTTP. Versions were Redis data
server 8.8.0, DuckDB 2.0.1, PostgreSQL 18.7 and ClickHouse 26.11.13.2.

Initial Software setup verified effective active 4x QPF before the baseline.
The changed pass also retains a fresh independent readback taken after baseline
completion and **before the changed build/query setup** in each
`changed/<suite>/redis-preflight.json`. All six completed suite passes have
independent postflight QPF/worker/routing, active-primary, RESP3 and TLS proofs.
Pre-rerun proofs were recovered from the controller's preserved pre-switch
export archives; the updated scripts preserve/export them automatically.

The main [harness method](../../README.md) and original
[comparison method](../sf01-ec2-four-databases-2026-12-07/README.md) describe
SQL adaptations, the fixed 2,557-row SSB calendar and the existing narrow Q78
reference correction. These were identical across the pair. Full result
multisets preserve duplicates and NULLs, with relative tolerance 1e-7 and absolute
1e-6. Primary validation does not assert output order or exact Arrow physical
type identity. Focused Go integration tests additionally compare exact decimal
types/scales, and paired Q1 Go profiles have identical typed-result digests.
These are informal query comparisons, not official TPC scores.

## Profiling evidence and limits

[Profile summaries](profiles/summary.json), [baseline CPU](profiles/baseline-cpu-top.txt),
[changed CPU](profiles/changed-cpu-top.txt),
[baseline allocations](profiles/baseline-alloc-top.txt), and
[changed allocations](profiles/changed-alloc-top.txt) preserve numeric metrics
and stack-only top reports. Raw profiles, binaries, paths and generated scripts
remain private.

The opt-in Go profile test read the loaded TPC-H Q1 fixture with four query
workers and four client CPUs/8 GiB. Its test-source hash and typed-result digest
match across revisions. One controlled CPU/alloc capture per revision used
memory sampling rate 4,096; profiles perturb execution and use Go Arrow, while
primary native measurements use C Arrow. The profiled executions took 8.134 and
3.795 seconds and allocated 6.385 and 2.189 GB. GC cycle counts increased from
63 to 87; total stop-the-world pauses were about 8.6 and 13.1 ms. Fewer allocation
bytes do not imply fewer GC cycles or a guaranteed peak-memory reduction.

Server-container CPU deltas around the full profile container were 5.63 and
5.33 CPU-seconds. These include connection/setup and background maintenance,
not isolated server-query CPU. Recorded memory peaks are container-lifetime
peaks, not per-query peaks. Extra preliminary profile attempts are excluded
from the selected pair and from native timings.

Warm-up diagnostics are not timed-run CPU attribution. Commands include
pipelined commands, not round trips; Redis wait sums worker time including pool
wait and decode. RESP counters include concurrent connection maintenance and
exclude TLS framing. The separate `partition_fetch_worker_seconds` timer is
not populated by the new typed projection path: its zero is **unmeasured fetch
time**, not evidence of zero fetch cost. `returned_tuples` counts emitted
partial states; it does not mean only 40 Redis rows were fetched.

## Script verification and operational findings

The saved [EC2 controller and repeat/profile instructions](../../ec2/README.md)
were exercised on these three owned hosts. The first TPC-H changed setup found
that its disposable client's DuckDB extension cache had disappeared with the
old container. It stopped before any timed query record. The repeat script was
fixed to install the pinned extension inside the new container before source
preparation, and the same driver pass resumed without reloading data. TPC-DS
used the corrected full repeat script from the start.

One collection attempt was rejected by the transport digest check when a
concurrent profile operation replaced that host's shared export archive. A
sequential retry verified successfully. No query data or timing was substituted.
Same-host profile/export operations must finish sequentially; different hosts
are independent. Final raw records retain every admitted sample, with no failed
or skipped query in either selected pass.

Checks: the full local verified-Software Go suite passed, focused current-source
decimal/partition/spill/error tests passed, unit-only Go tests, focused race
tests, native library build and go vet passed. The harness ran 133 tests:
132 passed and one explicit opt-in cgroup test skipped. Endpoint/profile opt-ins
in the broad Go suite were skipped; this is not a claim of live Flex/Cluster
coverage. Python syntax, generated remote programs, relative links, public
artifact privacy and SHA manifests were checked. See the
[change validation record](../../../../docs/sdlc/changes/exact-partial-aggregation-870/validation.md).

## Reproduce and cleanup

Use the [pinned example and EC2 instructions](../../ec2/README.md), privately
reverify current ownership/naming policy, provision three hosts, collect the
frozen revision, and run `repeat.py` at the changed full SHA above with
`--reuse-loaded`. Keep each pass in a distinct output directory. Reproduce the
paired report from the repository root:

```sh
python3 benchmarks/olap-release/paired_report.py \
  benchmarks/olap-release/results/issue870-sf01-ec2-2026-12-07/baseline \
  benchmarks/olap-release/results/issue870-sf01-ec2-2026-12-07/changed \
  --output benchmarks/olap-release/results/issue870-sf01-ec2-2026-12-07
```

All **three EC2 instances are confirmed terminated**, the owned temporary
security group was deleted and no owned root volumes remain. The dedicated
local Software fixture was also removed. [Cleanup evidence](cleanup.json)
records aggregate resource/cost data without infrastructure identifiers;
estimated compute was **$0.6852**, excluding storage, transfer and billing
adjustments. Credentials, internal policy references and operational receipts
remain private. Included [licenses/attributions](licenses/) accompany query SQL.
