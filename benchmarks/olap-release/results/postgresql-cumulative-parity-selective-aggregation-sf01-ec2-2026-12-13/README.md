# Cumulative PostgreSQL parity study with projected reductions and positional joins

The earlier matched round reduced the selected Redis query total by 16.5% and
left four queries above PostgreSQL's per-query latency. This round retains those
changes and tests structural work reductions on the same queries. PostgreSQL
uses selection and index access near the scan, can aggregate some inputs before
joins, and chooses join strategies and compatible orderings using estimated
costs. [Prior benchmark](https://github.com/redis/redis-adbc-driver/tree/fdd79c91fb7fb6011aced075dcc23c3c83d0c7f3/benchmarks/olap-release/results/postgresql-selective-reads-and-windows-sf01-ec2-2026-12-13) · [PostgreSQL EXPLAIN](https://www.postgresql.org/docs/19/using-explain.html) · [PostgreSQL 19 release notes](https://www.postgresql.org/docs/19/release-19.html)

## Changes under test

1. Compute the prefix-filtered decimal average and grouped anti-membership
   reduction in the Arrow module. Only exact partial sums and counts return
   to the driver, which finalizes SQL decimal precision.
2. Group the late lineitem, supplier, and finished-order join before witness
   checks. Keep row multiplicity and aggregate supplier names only after exact
   witness selection.
3. Derive a necessary ship-date bound from the selected sold dates before
   reading a snowflake branch. Retain the original pairwise date expression.
4. Use a proved singleton branch equality to append a second integer component
   to a snowflake probe key. Retain the generic duplicate-chain path when the
   input proof fails.
5. Keep positional rows through eligible FULL joins, SELECT, windows, and
   top-K selection. Preserve row order, SQL NULL behavior, and duplicate rows
   while avoiding repeated map materialization.

## Benchmark setup

Three dedicated Arm64 EC2 instances ran the same selected SSB, TPC-H, and
TPC-DS SF 0.1 queries. Each suite ran its cumulative baseline and candidate
on the same host. Both phases used the same data, SQL, and projection fields.
TPC-H included the supplier name and order status fields in both revisions.
A Linux client in the Redis container network namespace used RESP3 with
TLS certificate verification. Redis Software reported active 4× Query
Performance Factor. Independently checked results fully fetched one warm-up
and three measured executions. The canonical and synthetic gate measurements
use the same candidate binary in both modes.

[Q22 prefix driver](https://github.com/redis/redis-adbc-driver/pull/994) ·
[Q22 prefix module](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/50) ·
[Q21 grouped witnesses](https://github.com/redis/redis-adbc-driver/pull/993) ·
[Q72 date and join keys](https://github.com/redis/redis-adbc-driver/pull/992) ·
[Q51 positional execution](https://github.com/redis/redis-adbc-driver/pull/995)

| Component | Baseline SHA | Candidate SHA |
| --- | --- | --- |
| Driver | `68df3153ea92d76a0ebcdc4a2c79ab96ec6cc2ff` | `4014ae47b6b74f9ceef990730c95c79981cd354c` |
| Arrow module | `b563feb7dd79548a1e6706ea6cfb5b0368527b07` | `90efc707a0cba14c9a203e2f130921f01ec2dec2` |

The raw results record individual source pins. The frozen
Q22 source was `18c7605963c309f918a2652e1ec53a2cf72b973f`.
The later short-circuit guard in `bfd5f060c9d8ab83133e8b6ec5ff320d2c611d8c`
passed the exact direct-AVG gates and a regression where an outer prefix
rejects every row before an erroring scalar can run. The fixed revision is
reserved for the next cumulative baseline.

## Interpretation

TPC-H Q22 reached parity in this run. Redis fell from 168.50 to 8.67 ms
against a same-phase PostgreSQL median of 11.23 ms. Both prefix reductions
selected 10 pages in their respective gate tests. The composed path processed
30,000 represented input rows in the module and transferred zero Arrow scan
IPC. The two gate controls overlap and their individual speedups cannot be
added.

Early grouping cut TPC-H Q21 from 669.52 to 161.75 ms. The same-build gate
reproduced the improvement with 8,581 witness groups representing 8,590
outer rows. The gate reduced driver-decoded rows from 72,932 to zero and Arrow
scan IPC from 14.52 MB to zero. Q21 still took 2.15 times PostgreSQL's median.

TPC-DS Q51 fell from 795.77 to 658.61 ms and remains 4.10 times PostgreSQL's
median. Q72 increased from 1,507.18 to 1,551.78 ms and remains 12.27 times
PostgreSQL's median. The compound join control isolates local probe CPU, so
it selected zero lookups on canonical Q72. The shifted-date gate saved
57.9% on its selective fixture and added 3.3% on canonical Q72. The
after-measurement follow-up `e02ee4ff243fa70365811f2381837733b7f02085`
makes that date gate opt-in for future runs.

Five of nine candidate medians met or beat the same-phase PostgreSQL median.
SSB 2.1 was 0.9% above the strict threshold in this run. The other gaps were
TPC-H Q21 and TPC-DS Q51 and Q72. Parity remains open.

The pinned driver revisions passed their focused exact SQL checks on verified
Redis Software with active 4× QPF. Full Go suites passed, as did the Arm64
module build, locked Rust tests, and module protocol checks.

## Matched query timings

Suite totals sum query medians. Suite PostgreSQL totals are from the baseline phase. The per-query PostgreSQL reference is from the candidate phase on the same host.

| Suite | Validated pairs | Redis base (ms) | Redis candidate (ms) | Change | PostgreSQL (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB | 2 | 52.62 | 56.87 | +8.1% | 64.57 |
| TPC-H | 4 | 984.51 | 317.44 | -67.8% | 371.14 |
| TPC-DS | 3 | 2310.44 | 2218.04 | -4.0% | 306.86 |

| Query | Redis base (ms) | Redis candidate (ms) | PostgreSQL (ms) | Redis ÷ PostgreSQL | Rows |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB 2.1 | 26.14 | 29.80 | 29.55 | 1.01× | 280 |
| SSB 4.1 | 26.49 | 27.07 | 34.36 | 0.79× | 35 |
| TPC-H Q1 | 62.65 | 62.06 | 135.24 | 0.46× | 4 |
| TPC-H Q9 | 83.84 | 84.96 | 151.82 | 0.56× | 175 |
| TPC-H Q21 | 669.52 | 161.75 | 75.37 | 2.15× | 47 |
| TPC-H Q22 | 168.50 | 8.67 | 11.23 | 0.77× | 7 |
| TPC-DS Q42 | 7.49 | 7.65 | 19.14 | 0.40× | 4 |
| TPC-DS Q51 | 795.77 | 658.61 | 160.81 | 4.10× | 100 |
| TPC-DS Q72 | 1507.18 | 1551.78 | 126.47 | 12.27× | 49 |

Across 9 pairs, the sum of medians went from 3.348 s to 2.592 s (-22.56%).

## Same-build controls

Each SQL gate comparison finished eight measured runs per mode with identical result digests. A zero count in both modes indicates that the gate did not select its optimization on the measured SQL.

| Control | Off (ms) | On (ms) | Change | Work verified |
| --- | ---: | ---: | ---: | --- |
| Grouped outer witness on TPC-H Q21 | 677.984 | 166.279 | -75.47% | 0 → 8,581 segment witness outer groups |
| Projected average on TPC-H Q22 | 110.978 | 9.695 | -91.26% | 0 → 10 segment prefix mean pages |
| Grouped prefix anti reduction on TPC-H Q22 | 68.720 | 9.702 | -85.88% | 0 → 10 segment prefix anti aggregate pages |
| Derived date bound on TPC-DS Q72 | 1523.143 | 1573.210 | +3.29% | 0 → 1 snowflake date sideways demands |
| Compound snowflake key on TPC-DS Q72 | 1582.095 | 1577.269 | -0.31% | 0 → 0 snowflake cross key lookups |
| Positional SELECT on TPC-DS Q51 | 721.825 | 667.998 | -7.46% | 0 → 63,768 positional select rows |
| Positional FULL join on TPC-DS Q51 | 740.189 | 668.535 | -9.68% | 0 → 61,232 positional full join rows |
| Date or compound fixture (shifted date snowflake) | 679.453 | 285.877 | -57.93% | 0 → 1 snowflake date sideways demands |

The isolated Arm64 compound probe took 11.707 → 4.393 ms per operation (62.5% less time).

## EC2 teardown

All three instances terminated. No network interfaces remained at verification. AWS was still deleting 3 detached root volumes at verification. The elapsed instance usage upper bound was 40.78 instance-minutes. [Raw samples and cleanup receipt](results.json)
