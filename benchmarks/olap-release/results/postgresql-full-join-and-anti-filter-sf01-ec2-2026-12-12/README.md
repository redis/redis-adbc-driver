# PostgreSQL-inspired join work reduction at SF 0.1

PostgreSQL can combine selective scans, indexed semi- and anti-joins,
and aggregation before it materializes a large intermediate. PostgreSQL
18 improved B-tree access, hash joins and grouping, and added asynchronous
I/O. PostgreSQL 19 added more anti-join rewrites and eager aggregation.
[PostgreSQL 18 release notes](https://www.postgresql.org/docs/18/release-18.html) ·
[PostgreSQL 19 release notes](https://www.postgresql.org/docs/19/release-19.html) ·
[Prior PostgreSQL execution plans](../postgresql-witness-windows-sf01-ec2-2026-12-12/README.md)

This round targeted five sources of repeated work.

1. Apply exact anti-membership during the module scan to avoid transferring
   rows that the SQL executor already knows it must reject.
2. Use validated bounds to skip witness pages and shorten each key request.
   The previous draft entered a stacked base after that base merged into
   main, so the current main required a separate PR.
3. Use fixed-width integer and date equality keys for materialized full
   joins. This avoids formatting group keys as strings.
4. Put the right match positions in a contiguous link array. This avoids
   per-key match-list allocation while preserving output order. Timed
   together with fixed-width full-join keys.
5. Memoize the Arrow group ID for repeated exact numeric join groups.
   Keep the existing group encoding and merge behavior.

[Driver witness PR #978](https://github.com/redis/redis-adbc-driver/pull/978) ·
[Driver full join PR #979](https://github.com/redis/redis-adbc-driver/pull/979) ·
[Driver anti-membership PR #980](https://github.com/redis/redis-adbc-driver/pull/980) ·
[Arrow anti-membership PR #37](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/37) ·
[Arrow grouped join memo PR #38](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/38)

## Benchmark design

Three dedicated Arm64 EC2 m7g.2xlarge hosts independently ran selected
SSB, TPC-H and TPC-DS queries at SF 0.1. The baseline and candidate used
the same host, SQL, input manifests, Arrow projections and harness for
each suite. Redis Software used active 4× QPF, TLS verification, RESP3
and a 4 GiB no-eviction database. Each query ran one warm-up and three
timed full fetches with DuckDB result validation. PostgreSQL server
timings provide a reference.

The baseline includes the adaptive probe work from driver #977 and
module #36. The isolated experiments alternate one gate on the same
candidate, check result digests, and record its execution receipts.

| Component | Baseline | Candidate |
| --- | --- | --- |
| Driver | `9f6f1bb0` | `1794e95a` |
| Arrow module | `64259b91` | `d982efe6` |

## Matched query timings

Suite totals sum query medians. PostgreSQL is the baseline-phase reference.

| Suite | Validated pairs | Redis base (ms) | Redis candidate (ms) | Change | PostgreSQL (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB | 2 | 49.43 | 48.73 | -1.4% | 66.72 |
| TPC-H | 4 | 1290.94 | 1291.45 | +0.0% | 381.87 |
| TPC-DS | 3 | 2894.79 | 2825.42 | -2.4% | 320.32 |

| Query | Redis base (ms) | Redis candidate (ms) | PostgreSQL (ms) | Rows |
| --- | ---: | ---: | ---: | ---: |
| SSB 2.1 | 25.84 | 24.74 | 31.39 | 280 |
| SSB 4.1 | 23.59 | 24.00 | 35.33 | 35 |
| TPC-H Q1 | 60.79 | 55.83 | 133.07 | 4 |
| TPC-H Q9 | 82.92 | 83.14 | 159.01 | 175 |
| TPC-H Q21 | 906.01 | 909.55 | 79.65 | 47 |
| TPC-H Q22 | 241.22 | 242.94 | 10.14 | 7 |
| TPC-DS Q42 | 8.19 | 7.99 | 19.71 | 4 |
| TPC-DS Q51 | 891.04 | 846.22 | 163.93 | 100 |
| TPC-DS Q72 | 1995.56 | 1971.20 | 136.68 | 49 |

Across 9 pairs, the sum of medians went from 4.235 s to 4.166 s (-1.64%).

## Isolated controls

| Control | Off (ms) | On (ms) | Change |
| --- | ---: | ---: | ---: |
| TPC-H Q22 anti-membership | 244.537 | 244.351 | -0.08% |
| Projected anti-membership control | 272.231 | 108.602 | -60.11% |
| Sparse witness requests | 20.549 | 19.265 | -6.25% |
| Fixed-width full join | 418.240 | 372.456 | -10.95% |
| Numeric grouped Arrow join with repeats | 19.593 | 6.078 | -68.98% |
| Numeric grouped Arrow join with unique keys | 1.513 | 1.563 | +3.26% |

## Execution receipts

The synthetic anti-membership control ran with the default direct Arrow
statement path after the first attempt with benchmark statement overrides
failed to record the expected receipt. Eight trials per gate returned the
same checksum. The enabled path discarded 11,999 rows and transferred
2,787,592 bytes versus 4,319,176 bytes. Both settings read six inner
bitmap pages and 3,000 bitmap bytes. Canonical TPC-H Q22 recorded zero
filtered rows and equivalent timings with either gate setting. A
focused reproduction with the canonical SQL confirmed the materialized
customer scan requested ascending `__rowid`. The filter admission
rejects scans with requested sort order.

The sparse correlated witness control reduced pages from 10 to 2 and
request-key bytes from 3,216 to 1,600. The canonical Q21 check returned
identical results, read 89 pages with either gate setting, and sent
775,328 versus 778,080 request-key bytes with pruning enabled.

The fixed-width join control indexed 65,536 input rows with the
gate enabled and returned identical counts and sums. Canonical Q51
recorded 63,840 indexed rows and the same digest for all 100 result rows.
The canonical receipt is one fetch per setting. The matched nine-query
run provides the repeated canonical timing.

The repeated numeric grouping control reused 103,246 group IDs and
matched the independent aggregate state over 103,318 logical join
rows. The low-reuse control returned the same digest and recorded zero
memo hits. Its median was 1.513 ms with the memo disabled and 1.563 ms
with it enabled.

With the group memo enabled, canonical Q51 recorded 296 group-ID hits
across two module join plans. Q42 and Q72 recorded zero new memo hits.
Q72 used no module join plan. Each canonical check returned the same
result digest with the memo enabled and disabled.

[Query timings, independent checksums and execution receipts](results.json)

## Verification

The Go unit suites passed for the full join, restored witness, and
anti-membership driver changes. Focused Software tests validated the compact full join, the
restored witness pruning, and pre-transfer anti-membership including
NULLs and a prior failing expression. Both module drafts passed the
Arm64 build and 46 Rust tests on their respective pins.

## EC2 teardown

AWS confirmed that all three instances terminated and no related network
interfaces remained. Two root volumes were gone. One detached root volume
remained in AWS's `deleting` state at the final check on Dec 12 at
6:27 p.m. Pacific.
