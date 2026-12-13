# PostgreSQL-inspired selective reads and window execution on dedicated Arm64 EC2

PostgreSQL uses cardinality and cost estimates to choose between broad reads
and index-guided candidate reads. For a bitmap heap scan, an index supplies row
locations and the heap scan visits the relevant pages. PostgreSQL 18 added
asynchronous read support and improved hash join and GROUP BY operations.
PostgreSQL 19 improved read-ahead scheduling, allowed some aggregation before
joins, improved semijoin planning, and added radix sort paths. These changes
reduce the amount of input reaching later operators or lower the cost of
processing that input. [PostgreSQL EXPLAIN](https://www.postgresql.org/docs/18/using-explain.html) ·
[PostgreSQL 18 release notes](https://www.postgresql.org/docs/18/release-18.html) ·
[PostgreSQL 19 release notes](https://www.postgresql.org/docs/19/release-19.html)

## Changes under test

1. Keep a proven Search predicate when fetching moderately selective snowflake
   inputs. Bound the Redis request by disjoint row-ID ranges and recheck SQL
   predicates through the existing path.
2. Reuse an existing immutable page posting list for selective witness requests
   when visiting those entries costs less than scanning the page.
3. Use a bounded direct lookup for dense signed witness keys. Preserve the
   existing fallback for sparse or unsupported key spans.
4. Use a typed comparison for small integer and date window partitions. Keep
   SQL NULL ordering and stable input row order for ties.
5. Elide peer group storage when every call uses an eligible growing `ROWS`
   frame and only consumes row positions.

## Benchmark setup

Three dedicated m7g.2xlarge Arm64 EC2 instances each ran one suite at SF 0.1.
The baseline and candidate for each suite used the same instance, unchanged
input data and unchanged SQL. A Linux client in the Redis container network
namespace used TLS with certificate verification and RESP3. Redis Software
reported active 4× Query Performance Factor in both phases. Matches were
checked with an independent DuckDB execution. Query medians use three fully
fetched repetitions after one warm-up. Each gate comparison uses the same
candidate build in both modes and records its execution counter. These
measurements cover the selected warm workload and targeted controls at this scale.

| Component | Baseline SHA | Candidate SHA |
| --- | --- | --- |
| Driver | `0c50ed28bb6be65f29cfb7921e727b4fd3b0c40e` | `68df3153ea92d76a0ebcdc4a2c79ab96ec6cc2ff` |
| Arrow module | `b904f819dbfc9b723ee91db8de498610b4d4a572` | `b563feb7dd79548a1e6706ea6cfb5b0368527b07` |

The integrated driver contains window source `8ee68e558c528e480f88a15d3ada5f8ebb30e955`
and snowflake source `ecbb04344215bb0714750f1402c8f510d0796f3c`.
[Window execution](https://github.com/redis/redis-adbc-driver/pull/989) ·
[Bounded Search reads](https://github.com/redis/redis-adbc-driver/pull/990) ·
[Witness membership](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/47)

## Interpretation

The largest matched improvements came from two queries that used the bounded
Search candidate path. TPC-DS Q72 used 47 candidate chunks and fell from
1,969.19 to 1,559.46 ms with just that gate enabled. The matched revision
comparison decoded 429,040 → 275,376 rows on Q72 and transferred about
62.6 → 41.4 MB of Arrow IPC. TPC-H Q21 used 37 candidate chunks and its
matched revision comparison decoded 150,048 → 72,932 rows. The two witness
gates selected zero optimized pages on Q21. Their gains are demonstrated
by the direct dense and warm sparse witness controls. The synthetic Search
fixtures confirm the gate and exact output. Their Arrow IPC counters account
only for the small relations that use Arrow transport in those fixtures.

The Q51 controls ran 2,577 typed sorts or skipped 125,072 peer-layout rows
when their respective gates were enabled. The fixed-width sort control
isolates the comparison work from SQL materialization. The query changes
are smaller because each query still runs its other operators.

Redis met or beat PostgreSQL on five of the nine queries in this round.
Q21, Q22, Q51, and Q72 remain above the per-query parity target. The operator
counters are included with the raw samples to guide the next round.

The full driver Go suites, targeted exact SQL controls on Redis Software
with verified active 4× QPF, and the locked Arm64 Rust module tests passed.
The module suite passed 67 tests with three opt-in timing tests skipped.

## Matched query timings

Suite totals sum query medians. Suite PostgreSQL totals are from the baseline phase. The per-query PostgreSQL reference is from the candidate phase on the same host.

| Suite | Validated pairs | Redis base (ms) | Redis candidate (ms) | Change | PostgreSQL (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB | 2 | 54.72 | 53.68 | -1.9% | 63.97 |
| TPC-H | 4 | 1205.67 | 996.90 | -17.3% | 377.91 |
| TPC-DS | 3 | 2801.81 | 2339.65 | -16.5% | 313.41 |

| Query | Redis base (ms) | Redis candidate (ms) | PostgreSQL (ms) | Redis ÷ PostgreSQL | Rows |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB 2.1 | 27.90 | 26.26 | 29.61 | 0.89× | 280 |
| SSB 4.1 | 26.82 | 27.42 | 34.35 | 0.80× | 35 |
| TPC-H Q1 | 62.21 | 63.73 | 173.30 | 0.37× | 4 |
| TPC-H Q9 | 87.32 | 86.61 | 155.85 | 0.56× | 175 |
| TPC-H Q21 | 886.35 | 677.72 | 75.79 | 8.94× | 47 |
| TPC-H Q22 | 169.78 | 168.83 | 11.49 | 14.70× | 7 |
| TPC-DS Q42 | 8.16 | 7.76 | 19.08 | 0.41× | 4 |
| TPC-DS Q51 | 832.34 | 800.41 | 161.85 | 4.95× | 100 |
| TPC-DS Q72 | 1961.31 | 1531.48 | 131.58 | 11.64× | 49 |

Across 9 pairs, the sum of medians went from 4.062 s to 3.390 s (-16.54%).

## Same-build controls

Each gate used eight measured executions per mode with matching result digests.

| Control | Off (ms) | On (ms) | Change | Work verified |
| --- | ---: | ---: | ---: | --- |
| Short typed window sort | 187.550 | 184.491 | -1.63% | 0 → 1,024 window fixed width sort partitions |
| Skip prefix peers | 187.731 | 181.972 | -3.07% | 0 → 32,768 window peer layout skipped rows |
| Typed sort on canonical TPC-DS Q51 | 832.673 | 814.153 | -2.22% | 0 → 2,577 window fixed width sort partitions |
| Skip peers on canonical TPC-DS Q51 | 821.143 | 812.854 | -1.01% | 0 → 125,072 window peer layout skipped rows |
| Search narrowing on canonical TPC-DS Q72 | 1969.190 | 1559.459 | -20.81% | 0 → 47 parallel snowflake candidate chunks |
| Selective snowflake dimension fixture | 459.769 | 380.923 | -17.15% | 0 → 16 parallel snowflake candidate chunks |
| Selective snowflake fact fixture | 575.061 | 491.199 | -14.58% | 0 → 32 parallel snowflake candidate chunks |
| Dense signed witness keys | 3.371 | 1.869 | -44.56% | 0 → 8 segment witness dense pages |
| Warm selective witness postings | 1.878 | 0.685 | -63.55% | 0 → 8 segment witness postings pages |
| Cold postings fallback | 1.933 | 1.878 | -2.84% | 0 → 0 segment witness postings pages |
| Skewed postings fallback | 2.341 | 2.347 | +0.26% | 0 → 0 segment witness postings pages |
| Dense keys on canonical TPC-H Q21 | 692.349 | 691.861 | -0.07% | 0 → 0 segment witness dense pages |
| Warm postings on canonical TPC-H Q21 | 701.870 | 695.106 | -0.96% | 0 → 0 segment witness postings pages |

The selective snowflake dimension fixture recorded 35 → 35 rows and 7,481,808 → 7,145,872 bytes in the Arrow IPC trace.
The selective snowflake fact fixture recorded 65,571 → 65,571 rows and 13,847,184 → 13,723,536 bytes in the Arrow IPC trace.
The warm-postings fixture skipped 65,452 of 65,536 probe rows.

The isolated Arm64 sort of 1,024 date partitions of 32 rows took 6.062 → 1.684 ms per operation (72.2% less time). Allocations were 7,168 → 7,168 per operation. Bytes allocated were 204,800 → 237,568.

## EC2 teardown

All three instances terminated. No network interfaces remained at verification. AWS was still deleting 3 detached root volumes at verification. The elapsed instance usage upper bound was 47.76 instance-minutes. [Raw samples and cleanup receipt](results.json)
