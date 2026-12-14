# Managed aggregate input specialization: #898

Measured on 2026-12-08 using three dedicated EC2 m7g.2xlarge hosts, one per suite. All 134 queries completed on all four products, with complete fetched-result validation: **4,288 validated executions** across fresh baseline and changed passes (one warm-up and three timed executions per query/product/pass). Native cross-engine validation uses the harness's recorded numeric tolerances and ordering rules; it does not assert identical Arrow physical types. No SF 1 or SF 10 runs.

Seconds below are sums of per-query medians, including full fetch, for the changed native ADBC library.

| Suite, SF 0.1 | Queries | DuckDB | Redis | PostgreSQL | ClickHouse |
|---|---:|---:|---:|---:|---:|
| SSB | 13 | 0.0729 | 4.1034 | 0.2734 | 0.2420 |
| TPC-H | 22 | 0.2034 | 28.1702 | 1.1258 | 0.5817 |
| TPC-DS | 99 | 1.0880 | 91.9024 | 35.2804 | 4.0397 |

## Controlled change

| Suite | Fresh baseline seconds | Changed seconds | Time change |
|---|---:|---:|---:|
| SSB | 4.094744 | 4.103412 | +0.21% |
| TPC-H | 28.436564 | 28.170197 | -0.94% |
| TPC-DS | 91.905292 | 91.902355 | -0.003% |

Suite totals are essentially flat. The selected TPC-H Q1 balanced native control measured **3.069917 → 2.956114 seconds (-3.71%)** over eight fresh client cases in ABBAABBA order. Its 64 additional validated outputs are separate from primary coverage. See [native control](NATIVE_CONTROL.md), [paired report](COMPARISON.md) and [historical comparison with the previous canonical run](vs-previous-canonical/COMPARISON.md). Historical changes are +0.14% SSB, -1.35% TPC-H and -0.18% TPC-DS; fresh-host variation prevents attributing them entirely to this implementation.

Baseline `b3157cec1fe863556c072615564bd542c308b072` has exactly the same Go tree as previous measured canonical merge `dd3fbd250505535aef617e840359c76d06d51542`. Changed source is `6f27b32aa407e4e1107d07e6115a85fff9bb7281`. Both use canonical go-redis `v9.24.2-0.20261208160805-fb01e370b508`, with no temporary replacement. [Dependency audit](dependency-audit.json) binds all six native library hashes and module receipts. Report-only commits following the measured commit preserve its Go tree.

## What changed and where it helps

Eligible managed scan-to-aggregate inputs decode into prebound positional slots, avoiding intermediate raw row maps and field-name lookups. The shared RESP grammar validates the full frame first; retained values own their bytes. Unsupported plans select the existing path before dispatch. Native HASH fetching, command shape, batching and join layouts are unchanged. **#679 remains with the other session.**

[Attribution profiles](profiles/REVISION_COMPARISON.md) cover Q1/Q9 in TPC-H and Q4/Q76 in TPC-DS, three executions per source/query (24 total). Q1 allocated bytes fell **24.73%**, allocations **18.36%**; native warm-up command count stayed **591,970**. Q9/Q4/Q76 allocation reductions were approximately 0.01%/0.11%/1.00%. Profile timings use Go Arrow plus instrumentation and are separate from primary C Arrow timings.

[Fresh-process memory controls](memory-controls/RESULTS.md) add 24 validated executions without CPU/allocation/PING profiling. Q1 sampled heap rose 100.103 → 103.897 MiB; RSS was nearly flat (182.895 → 182.379 MiB), and cgroup peak rose 116.879 → 117.500 MiB. Other selected queries had lower sampled peaks. These are mixed results, not evidence of a universal peak-memory reduction. Sampling/GC perturbs execution. Instrumented Q1 PING p99 worsened 13.327 → 14.373 ms; no tail-latency SLO improvement is claimed.

## Environment and validation

Redis Software 8.8.0 **RAM**, one primary shard, active **4x QPF**, six effective Search workers, mnp routing, 32 connections, noeviction, authenticated TLS/RESP3; verified before and after. PostgreSQL 18.7 and ClickHouse 26.11.13.2 use their SQL interfaces; Redis uses this driver's SQL/ADBC interface. Server CPU set 0–3, client 4–7, client memory 8 GiB/GOMAXPROCS=4; Redis database 4 GiB/container 16 GiB, PostgreSQL and ClickHouse 8 GiB limits. Native HASH batching stayed disabled. Both passes share preloaded fixtures and identical source/query/runtime-harness hashes. Product results reflect these settings and this small scale, not universal rankings.

[Evidence audit](evidence-audit.json), [Software correctness validation](software-validation.json), [source scope](source-change-scope.json), [publication audit](publication-audit.json) and [cleanup](cleanup.json) are saved. Local full Software tests passed: 1,826 PASS, 467 SKIP, zero failures; pure Go, focused race and live paginated cancellation race tests passed. Python harness tests: 195 tests, three skips. All three instances were verified terminated, root volumes removed and the owned temporary security group deleted. Compute upper estimate: **$0.8035**, excluding storage/network and billing adjustments. Credentials, licenses, deployment identifiers and raw operational archives remain private.

See [RUNBOOK](RUNBOOK.md) and [script hashes](scripts.json) to reproduce. Historical studies remain unchanged.
