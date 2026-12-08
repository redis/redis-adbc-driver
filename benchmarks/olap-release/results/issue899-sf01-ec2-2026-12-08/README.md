# Exact decimal expression scratch: #899

Measured on 2026-12-08, using three dedicated EC2 m7g.2xlarge hosts, one per suite, **Redis Software 8.8.0 RAM with verified active 4x QPF**. All **134 queries** passed complete fetched-result validation on Redis, DuckDB, PostgreSQL and ClickHouse. Fresh baseline and changed passes contain **4,288 validated outputs**, one warm-up and three timed executions per product/query/pass. No SF 1 or SF 10 runs.

Seconds below are sums of per-query native C Arrow medians including full fetch.

| Suite | Queries | DuckDB | Redis | PostgreSQL | ClickHouse |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13 | 0.0744 | 4.1029 | 0.2756 | 0.2482 |
| TPC-H, SF 0.1 | 22 | 0.2043 | 28.3076 | 1.1452 | 0.5996 |
| TPC-DS, SF 0.1 | 99 | 1.0787 | 91.2318 | 35.2351 | 3.9991 |

## Fresh same-host comparison

| Suite | Fresh baseline seconds | Changed seconds | Time change |
|---|---:|---:|---:|
| SSB | 4.109028 | 4.102873 | -0.15% |
| TPC-H | 28.595371 | 28.307571 | -1.01% |
| TPC-DS | 91.273244 | 91.231810 | -0.05% |

The targeted Q1 benefit repeats in a balanced native control: **2.987931 → 2.837340 seconds (-5.04%)**. Separate attribution profiles show **36.86% fewer allocated bytes** and **44.98% fewer allocations**. Allocation savings are larger than the native latency gain; this does not close Redis's broad performance gap to these products.

[Paired report](COMPARISON.md) verifies identical loaded data, SQL, resource profiles and six runtime harness hashes. [Comparison with the previous #898 run](vs-previous-898/COMPARISON.md) is historical and uses fresh hosts; inspect environment variation before attributing those deltas to the driver. Relative to that saved run, Redis totals are **-0.01% SSB, +0.49% TPC-H (slower), and -0.73% TPC-DS**. These small historical changes include host/run variation and are separate from the controlled arithmetic comparison. Baseline `88e23655e408a7787c80beeebc13021c69f15d3b` is the merged #898 source and has exactly the same Go tree as its measured implementation `6f27b32aa407e4e1107d07e6115a85fff9bb7281`. Changed source is **`3510a074d2a9e2ebf7b99b8bf55d50e2a1aa359c`**. Report-only commits preserve that Go tree. This isolated pair excludes the concurrent #677/#679 merges into main; PR CI checks integration with the current merge target. Both use canonical go-redis `v9.24.2-0.20261208160805-fb01e370b508`, no replacement; six [native dependency receipts](dependency-audit.json) bind the measured libraries.

## Implementation and attribution

The existing per-worker aggregate expression DAG now owns reusable big-integer destinations and lazily cached scale powers for eligible decimal `+`, `-` and `*`. Runtime types/scales still determine the exact result type. SUM/AVG copy digits before the next row reuses scratch. Division, casts, unknown literals and unsupported shapes use the established evaluator. Cached digit backing storage retained across rows is capped at **1 MiB per worker**; node headers are additional, and a single operation can transiently exceed that retention cap. Completion/cancellation clears scratch and operand references. No fixed-width approximation or borrowed public result values.

[#679 remains untouched](source-change-scope.json). Managed raw/positional decoding, HASH command shape/batching, generic arithmetic, group accumulation, merge and spill strategy are unchanged. The code change is the existing DAG's arithmetic handoff plus cleanup.

Fresh baseline Q1 profiles attribute 21.09% cumulative sampled CPU and 36.76% cumulative allocation bytes to `binaryOp`; those shares overlap caller stacks and are not predicted elapsed savings. [Before/after profiles](profiles/REVISION_COMPARISON.md) cover TPC-H Q1/Q9 and TPC-DS Q4/Q76, three executions per source/query, **24 validated typed outputs**. They retain client CPU/GC, allocation objects/bytes, wire bytes, command counts, server CPU and instrumented PING distributions. Q1 profile command count is 591,973 for both sources. Instrumented Go Arrow timings are separate from primary native C Arrow timings. Q9/Q4/Q76 allocation traffic is essentially unchanged. Instrumented Q4/Q76 PING p99 rose from 2.256 → 2.626 ms and 0.750 → 1.245 ms, respectively; these are perturbed probes, not controlled-load tail-latency SLO measurements.

[Four alternating-order native controls](NATIVE_CONTROLS.md) add **256 validated outputs**. [Fresh-process memory controls](memory-controls/RESULTS.md) add **24 exact typed validations** without CPU/allocation/PING profiling. Q1 sampled heap, RSS and cgroup peaks fell; Q9 sampled heap and RSS rose modestly despite essentially unchanged allocation traffic. Read all four controls and regressions. Sampling/GC perturbs execution; allocation traffic is not live heap or peak RSS, and no universal memory or tail-latency guarantee is claimed. The [local multiplication microbenchmark](arithmetic-microbenchmark.json) isolates arithmetic allocations (80 B/two allocations → zero steady-state allocations); it excludes DAG traversal, Redis, grouping and Arrow and does not predict query speedup.

## Environment, validation and cleanup

Redis Software 8.8.0 RAM, one primary shard, active scaling factor 4, six effective Search workers, mnp/32 connections, noeviction, authenticated verified TLS/RESP3, read back before/after. PostgreSQL 18.7 and ClickHouse 26.11.13.2 use SQL interfaces; Redis uses this driver's SQL/ADBC interface. All actual product/package versions are retained in environment records. Server CPUs 0–3, client 4–7/GOMAXPROCS=4, client memory 8 GiB; Redis database 4 GiB/container 16 GiB, PostgreSQL/ClickHouse 8 GiB. Native HASH batching disabled. Reused loaded fixtures throughout. These small-scale results apply to these settings. Native cross-engine validation retains recorded numeric tolerances and ordering rules; exact Arrow physical types/order are not asserted across products. Selected Go attribution/memory controls compare exact typed multisets across driver revisions.

[Evidence audit](evidence-audit.json), [Software correctness validation](software-validation.json), [publication audit](publication-audit.json) and [cleanup](cleanup.json) are saved. Full local Software tests and focused race/pure Go/vet/build/function inventory checks passed; see the validation receipt for counts/skips. Python reporting/controller tests: 196 tests, three skips. All three owned instances terminated, root volumes absent and temporary owned security group deleted. Finished SSB/TPC-H hosts were released early after evidence collection. Compute upper estimate: **$0.5437**, excluding storage/network and billing adjustments; early-host termination receipts bound their cost. Credentials, licenses, infrastructure identifiers and raw operational archives remain private.

[Replay runbook](RUNBOOK.md) and [saved script hashes](scripts.json). The offline record-binding utility was added after measurement; execution-script identities remain bound to the frozen runtime script. Previous studies remain unchanged.
