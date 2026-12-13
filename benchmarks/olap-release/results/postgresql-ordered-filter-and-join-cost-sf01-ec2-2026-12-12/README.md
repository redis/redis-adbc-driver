# PostgreSQL-inspired ordered filters and join execution at SF 0.1

PostgreSQL combines index order, cost estimates, and execution strategies
to avoid scanning, sorting, and transferring unnecessary rows. PostgreSQL
18 improved hash joins and grouping and added asynchronous reads.
PostgreSQL 19 extends anti-join planning, incremental sort, and eager
aggregation. It also improves read-ahead scheduling for large requests.
[PostgreSQL 18 release notes](https://www.postgresql.org/docs/18/release-18.html) ·
[PostgreSQL 19 release notes](https://www.postgresql.org/docs/19/release-19.html) ·
[Prior execution plan evidence](../postgresql-witness-windows-sf01-ec2-2026-12-12/README.md)

This round implemented five changes.

1. Allow exact pre-transfer anti-membership on an eligible ordered
   managed scan while retaining its row-ID ordering.
2. Use fixed-width equality keys for eligible materialized INNER
   and LEFT joins.
3. Use a direct array for dense single-integer build keys.
4. Skip index construction when exact integer input ranges cannot
   match.
5. Balance eligible parallel module joins by estimated join work
   across contiguous page ranges, preserving deterministic merge order.

## Benchmark design

Three dedicated Arm64 EC2 m7g.2xlarge hosts ran selected SSB, TPC-H and
TPC-DS queries at SF 0.1. Each suite ran its baseline and candidate
on the same host, with the same data, SQL, projections and harness.
Redis Software used verified active 4× QPF, TLS, RESP3 and a 4 GiB
no-eviction database. Each query ran one warm-up and three timed full
fetches with DuckDB result validation. PostgreSQL is a reference.
The isolated controls alternate gates on the same candidate and verify
results separately from performance receipts.

The baseline includes the previous driver and module join optimizations.
[Prior matched comparison](../postgresql-full-join-and-anti-filter-sf01-ec2-2026-12-12/README.md)

[Driver join PR #981](https://github.com/redis/redis-adbc-driver/pull/981) ·
[Driver ordered filter PR #982](https://github.com/redis/redis-adbc-driver/pull/982) ·
[Arrow module PR #40](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/40)

| Component | Baseline | Candidate |
| --- | --- | --- |
| Driver | `64c40c25` | `55ccb1b7` |
| Arrow module | `242f829b` | `a2fadab6` |

## Matched query timings

Suite totals sum query medians. PostgreSQL is the baseline-phase reference.

| Suite | Validated pairs | Redis base (ms) | Redis candidate (ms) | Change | PostgreSQL (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB | 2 | 48.27 | 48.41 | +0.3% | 64.98 |
| TPC-H | 4 | 1227.74 | 1158.65 | -5.6% | 359.66 |
| TPC-DS | 3 | 2855.16 | 2852.74 | -0.1% | 319.78 |

| Query | Redis base (ms) | Redis candidate (ms) | PostgreSQL (ms) | Rows |
| --- | ---: | ---: | ---: | ---: |
| SSB 2.1 | 24.72 | 24.79 | 30.11 | 280 |
| SSB 4.1 | 23.55 | 23.62 | 34.87 | 35 |
| TPC-H Q1 | 53.96 | 52.23 | 133.27 | 4 |
| TPC-H Q9 | 74.06 | 75.12 | 148.63 | 175 |
| TPC-H Q21 | 868.15 | 869.46 | 67.24 | 47 |
| TPC-H Q22 | 231.58 | 161.84 | 10.52 | 7 |
| TPC-DS Q42 | 7.93 | 8.04 | 19.59 | 4 |
| TPC-DS Q51 | 854.15 | 838.62 | 164.44 | 100 |
| TPC-DS Q72 | 1993.08 | 2006.08 | 135.75 | 49 |

Across 9 pairs, the sum of medians went from 4.131 s to 4.060 s (-1.73%).

## Isolated controls

| Control | Off (ms) | On (ms) | Change |
| --- | ---: | ---: | ---: |
| TPC-H Q22 ordered anti-membership | 233.867 | 164.669 | -29.59% |
| Typed sparse left join | 251.754 | 230.967 | -8.26% |
| Dense left join | 217.776 | 212.455 | -2.44% |
| Disjoint left join | 189.985 | 186.567 | -1.80% |
| Skewed pages | 18.240 | 9.660 | -47.04% |
| Balanced pages | 9.633 | 9.657 | +0.26% |

## Scope and receipts

The canonical TPC-H Q22 gate changed only ordered anti-membership
on the combined driver binary. All eight executions per gate matched
the same ordered output. When enabled, the filter omitted 4,466 rows
before transfer. IPC moved from 3,054,664 bytes to 2,365,352 bytes and
decoded rows from 20,345 to 13,596. The existing keyset stayed at 31
pages and 7,500 bytes with either setting. The primary A/B comparison
uses both driver changes and the module change together.

The three materialized join controls each ran eight trials per gate.
The sparse typed index recorded 65,536 input rows, the dense index
recorded 32,768 build rows, and the disjoint proof skipped one build.
Independent row counts and sums matched with each gate on and off.

The module control independently checked ordered aggregate results on
389,712 logical joined rows. Rebalancing moved the skewed split from
two pages to one. The balanced case kept its two-page split with either
gate. This path requires an eligible parallel INNER join with COUNT,
MIN or MAX. Checked SUM retains the existing split.

Canonical Q51 used the previously merged FULL join index with 63,840
input rows. The new materialized INNER and LEFT paths recorded no use
on canonical Q51 or Q72 in this fixture. Q72 still decoded roughly
429,000 input rows. The balanced scheduling result is from the
isolated module control.

[Query timings, checksums, and execution receipts](results.json)

## Verification

The full Go unit suites and focused SQL tests passed for both driver
drafts, including ordered row-ID output, NULLs, duplicates and range
checks. The module passed its Arm64 release build, 48 Rust tests and
the Go ingest suite.

## EC2 teardown

AWS confirmed termination of all three instances and zero related
network interfaces. The TPC-DS root volume had been removed. Two
detached root volumes were still marked `deleting` at the final
check on Dec 12 at 6:52 p.m. Pacific.
