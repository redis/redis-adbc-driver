# PostgreSQL-inspired witness and join execution at SF 0.1

PostgreSQL uses index order, cost estimates, and selective joins to
keep work out of later operators. PostgreSQL 18 improved hash joins
and grouping and added asynchronous reads. PostgreSQL 19 expanded
anti-join planning, allows eager aggregation before eligible joins,
and improves incremental sort and read-ahead scheduling.
[PostgreSQL 18 release notes](https://www.postgresql.org/docs/18/release-18.html) ·
[PostgreSQL 19 release notes](https://www.postgresql.org/docs/19/release-19.html) ·
[Prior PostgreSQL plan analysis](../postgresql-witness-windows-sf01-ec2-2026-12-12/README.md)

This round implements five changes.

1. Reject proven-false integer join predicates before finishing an
   eligible snowflake join selection.
2. Use an offset-indexed lookup for eligible dense integer build keys
   inside the module.
3. Read projected witness replies in bounded chunks.
4. Reuse the ordered requested-key cursor across increasing witness
   records.
5. Pack narrowed witness commands under the existing byte cap rather
   than reserving the full key list for each command.

[Driver witness PR #984](https://github.com/redis/redis-adbc-driver/pull/984) ·
[Driver early residual PR #985](https://github.com/redis/redis-adbc-driver/pull/985) ·
[Arrow module dense lookup PR #43](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/43)

## Benchmark design

Three dedicated Arm64 EC2 m7g.2xlarge hosts ran selected SSB, TPC-H and
TPC-DS queries at SF 0.1. Each suite ran the baseline and candidate on
the same host with identical input data, query selection, projections
and harness. Redis Software used verified active 4× QPF, TLS and RESP3.
Each query ran one warm-up and three full-fetch timings, validated
against DuckDB. PostgreSQL is a reference.

| Component | Baseline | Candidate |
| --- | --- | --- |
| Driver | `3515b34b` | `1dfa52f3` |
| Arrow module | `e363957c` | `d98294cd` |

The driver candidate combines both driver drafts. The module candidate
pins the dense lookup draft before its follow-up merge with module
main. This keeps the measurements tied to the same baseline code. The
conflict resolution on PR #43 is `1e25bf84`. It passed the Arm64
release build, 60 Rust tests, Go ingest tests, and packaging checks.

## Matched query timings

Suite totals sum query medians. PostgreSQL is the baseline-phase reference.

| Suite | Validated pairs | Redis base (ms) | Redis candidate (ms) | Change | PostgreSQL (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB | 2 | 47.33 | 47.17 | -0.3% | 66.44 |
| TPC-H | 4 | 1169.36 | 1173.00 | +0.3% | 363.14 |
| TPC-DS | 3 | 2760.82 | 2784.09 | +0.8% | 309.28 |

| Query | Redis base (ms) | Redis candidate (ms) | PostgreSQL (ms) | Rows |
| --- | ---: | ---: | ---: | ---: |
| SSB 2.1 | 24.61 | 25.11 | 30.58 | 280 |
| SSB 4.1 | 22.73 | 22.06 | 35.86 | 35 |
| TPC-H Q1 | 52.43 | 55.68 | 130.77 | 4 |
| TPC-H Q9 | 76.83 | 80.98 | 151.94 | 175 |
| TPC-H Q21 | 873.62 | 872.47 | 69.64 | 47 |
| TPC-H Q22 | 166.48 | 163.87 | 10.79 | 7 |
| TPC-DS Q42 | 7.56 | 8.00 | 18.82 | 4 |
| TPC-DS Q51 | 825.51 | 827.82 | 161.35 | 100 |
| TPC-DS Q72 | 1927.74 | 1948.28 | 129.12 | 49 |

Across 9 pairs, the sum of medians went from 3.978 s to 4.004 s (+0.67%).

## Isolated controls

| Control | Off (ms) | On (ms) | Change |
| --- | ---: | ---: | ---: |
| TPC-H Q21 witness bundle | 890.268 | 888.190 | -0.23% |
| TPC-H Q21 chunked replies | 890.268 | 888.233 | -0.23% |
| TPC-H Q21 ordered key cursor | 890.268 | 885.010 | -0.59% |
| TPC-DS Q72 early integer residual | 1973.446 | 1978.581 | +0.26% |
| Dense module lookup | 8.325 | 6.172 | -25.86% |
| Sparse module fallback | 8.368 | 8.267 | -1.20% |
| Adaptive key waves | 382.639 | 380.971 | -0.44% |

## Scope and receipts

The canonical Q21 controls used eight timed executions for each of four
gate configurations on one candidate. Every configuration returned the
same ordered output. With all changes enabled, the driver recorded 12
streamed replies and 4,641 cursor hits, with three request waves in
both modes. The chunked reply path limits allocations per reply.
The timings showed little end-to-end latency change on this query.

The banded control used 32,768 distinct requested keys over 64
projection pages and returned the same 8,192 qualifying rows. The
adaptive byte budget reduced request waves from three to two.
Request and reply payload receipts stayed fixed.

The early integer residual rejected 2,798 partial selections on a
focused local Redis Software fixture while preserving independent
SQL counts and sums. Canonical Q72 reported zero such rejections in
both modes, with 44,760 probe rows and 17,813 join input rows. This
canonical test gives no evidence of an early-residual speedup.

The dense module fixture returned identical ordered aggregates with
two direct lookup dimensions selected when enabled. Median probe
time was 8.325 to 6.172 ms, with median prepare plus probe time
8.691 to 6.491 ms. The sparse control selected zero dense lookups.

[Queries, timings, result checks, and execution receipts](results.json)

## Verification

The full Go unit suites passed for both driver changes. The witness
tests passed on verified Redis Software, including malformed and
fragmented replies and exact sparse witness results. The Q72 draft's
focused SQL test passed under both gates. The timed module pin passed
the Arm64 release build, 49 Rust tests, and Go ingest checks.

## EC2 teardown

AWS confirmed all three instances terminated and no related network
interfaces remained. Two root volumes had been removed. One detached
root volume was still marked `deleting` at the final check on Dec 12
at 8:35 p.m. Pacific.
