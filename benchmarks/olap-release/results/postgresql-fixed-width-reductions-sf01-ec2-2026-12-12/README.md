# PostgreSQL-inspired windows and projected reductions at SF 0.1

PostgreSQL 19 extends how far it can push aggregation below joins and
improves semi-join planning and sort performance. PostgreSQL 18 added
asynchronous reads. The PostgreSQL plans recorded for our prior workloads
also show bitmap and covering index probes, per-worker partial aggregation,
and early reductions before window evaluation.
[PostgreSQL 19 release notes](https://www.postgresql.org/docs/19/release-19.html) ·
[PostgreSQL 18 release notes](https://www.postgresql.org/docs/18/release-18.html) ·
[Prior PostgreSQL execution plans](../postgresql-witness-windows-sf01-ec2-2026-12-12/README.md)

This round evaluated five changes. The order reflects the remaining
workload gaps and the amount of repeated work each change targets.

1. Reuse projected anti-join membership across outer scan pages and
   restore the cheaper positional decoder when its prerequisites hold.
2. Compress identical terminal build states in eligible projected joins
   with computed aggregate inputs. Preserve exact evaluated aggregate
   states, original run order and logical fanout.
3. Evaluate explicit running MIN and MAX frames with one state per
   partition instead of frame bounds and a deque.
4. Assign integer window partition IDs directly without formatting
   and hashing an encoded string for each row.
5. Radix-sort large unsorted single-key window partitions with signed
   integer or DATE keys. Reuse existing order when the earlier proof succeeds.

[Driver membership PR #976](https://github.com/redis/redis-adbc-driver/pull/976) ·
[Arrow module PR #35](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/35) ·
[Driver windows PR #975](https://github.com/redis/redis-adbc-driver/pull/975)

## Benchmark design

Each of the three SF 0.1 suites ran its baseline and candidate on its own
dedicated Arm64 EC2 m7g.2xlarge instance. Both phases used the same SQL, input
manifests, Arrow projections, and harness. Redis Software ran with active
4× QPF, TLS verification, RESP3, and a 4 GiB no-eviction database. Each
query ran one warm-up and three timed full fetches with result checks
against DuckDB.

| Component | Baseline | Candidate |
| --- | --- | --- |
| Driver | `3ee7a1eb` | `ed1c2a19` |
| Arrow module | `1466817a` | `e3f1f338` |

The candidate driver includes both driver drafts. The SQL controls run
on the same combined binary, alternating the relevant gate on and off.
The projected aggregate exercises the module directly and compares the
two module revisions. Timing scripts retain execution receipts and
verify output digests for each control.

## Matched query timings

Suite totals sum query medians. PostgreSQL is the baseline-phase reference.

| Suite | Validated pairs | Redis base (ms) | Redis candidate (ms) | Change | PostgreSQL (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB | 2 | 49.93 | 48.95 | -2.0% | 68.55 |
| TPC-H | 4 | 1270.37 | 1259.10 | -0.9% | 372.81 |
| TPC-DS | 3 | 2961.27 | 2922.36 | -1.3% | 319.37 |

| Query | Redis base (ms) | Redis candidate (ms) | PostgreSQL (ms) | Rows |
| --- | ---: | ---: | ---: | ---: |
| SSB 2.1 | 26.16 | 25.22 | 30.54 | 280 |
| SSB 4.1 | 23.77 | 23.73 | 38.01 | 35 |
| TPC-H Q1 | 60.05 | 58.93 | 133.78 | 4 |
| TPC-H Q9 | 77.44 | 77.88 | 154.57 | 175 |
| TPC-H Q21 | 888.97 | 887.45 | 74.47 | 47 |
| TPC-H Q22 | 243.92 | 234.83 | 9.98 | 7 |
| TPC-DS Q42 | 8.48 | 8.00 | 19.67 | 4 |
| TPC-DS Q51 | 926.23 | 901.73 | 163.35 | 100 |
| TPC-DS Q72 | 2026.55 | 2012.64 | 136.34 | 49 |

Across 9 pairs, the sum of medians went from 4.282 s to 4.230 s (-1.19%). Q21 and Q22 still spent much longer in Redis than in
PostgreSQL on this fixture. The isolated results establish which exact
work the optimizations reduced.

## Isolated controls

| Control | Off or base (ms) | On or candidate (ms) | Change |
| --- | ---: | ---: | ---: |
| TPC-H Q22 membership reuse | 244.335 | 241.302 | -1.24% |
| Projected anti-join control | 219.708 | 203.046 | -7.58% |
| Running MAX | 295.650 | 293.084 | -0.87% |
| Integer PARTITION BY | 217.912 | 208.735 | -4.21% |
| Text PARTITION BY fallback | 230.020 | 230.603 | +0.25% |
| Unsorted integer ORDER BY | 272.507 | 221.737 | -18.63% |
| Already ordered integer fallback | 123.205 | 126.916 | +3.01% |
| Projected aggregate with equal runs | 12.491 | 2.687 | -78.49% |
| Projected aggregate with alternating states | 12.177 | 12.275 | +0.80% |

The SQL controls used eight timed trials per setting and matched result
digests. On Q22, reuse skipped preparation on one outer page. The
synthetic anti-join reused seven pages and could decode all seven
positionally. Both retained the same bitmap page and byte counts with
or without reuse.

The module control compared 30 validated prepare-and-probe trials
per revision and input shape. The repeated-state input represented
262,113 logical LEFT JOIN rows. The new path collapsed 3,584 physical
build entries with matching aggregate states. Alternating states
recorded zero collapsed rows. Canonical Q72 returned identical 49-row
digests. Neither revision reported a module join plan. The candidate
recorded zero weighted build reductions and retained the driver join.

In single gate observations, canonical Q51 returned the same 100-row
multiset. With the relevant gates enabled it assigned 125,072 rows
using integer partition keys, evaluated 122,464 running extrema
results, and used no radix partitions. The unsorted positive control
used one radix partition. Its already-ordered counterpart retained
the existing order and recorded zero radix partitions.

Driver PR #975 incorporated a shared deterministic cancellation
checkpoint after timing. The pinned candidate already checked the
query context at the same radix loop intervals.

[Query timings, independent checksums and execution receipts](results.json)

## Verification

Focused SQL tests on Redis Software passed for the anti-join and each
window gate. The radix cancellation test cancelled an active sort and
verified that no partial reader escaped. The module’s Arm64 release build,
40 Rust tests, and Go ingest tests passed.

[Window verification plan](../../../../docs/sdlc/changes/window-integer-radix/plan.md)

## EC2 teardown

AWS confirmed termination of all three instances and zero surviving
network interfaces for this run. One root volume was gone and two
detached root volumes were still in AWS's `deleting` state at the final
check on Dec 12 at 6:04 p.m. Pacific.
