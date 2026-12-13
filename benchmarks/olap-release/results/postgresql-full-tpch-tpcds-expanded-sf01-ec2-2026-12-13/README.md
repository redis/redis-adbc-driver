# TPC-H and TPC-DS on Redis ADBC and PostgreSQL 18.7

December 13, 2026. TPC-H SF 0.1 includes 22 queries. TPC-DS SF 0.1 includes 99 queries. Timings use one warmup and three measured full fetches per engine and query. Totals sum query medians. Each phase used dedicated Arm64 EC2, Redis Software with verified active 4× QPF, and Arrow mode over RESP3 with TLS. The other result validators were DuckDB and ClickHouse.

## Full-suite measurements

| Profile and driver build | Suite | Redis baseline | Redis candidate | PostgreSQL candidate | Within margin |
| --- | --- | ---: | ---: | ---: | ---: |
| Canonical, merged driver `57760e22` and module `cc894e9b` | TPC-H | 2.815 s | 1.897 s | 1.132 s | 7/22 |
| Canonical, same builds | TPC-DS | 40.417 s | 38.819 s | 35.309 s | 18/99 |
| Expanded, driver `71a88646` to `ce8f57ca`, module `93dd82ad` | TPC-H | 1.802 s | 1.529 s | 1.176 s | 9/22 |
| Expanded, driver `71a88646` to `4c023178`, module `93dd82ad` | TPC-DS | 38.244 s | 37.392 s | 35.572 s | 20/99 |
| Expanded plus projected partsupp availability, driver `71a88646` to `a80b0ade`, module `bd1e273c` | TPC-H | 1.666 s | 1.369 s | 1.143 s | 8/22 |
| Narrow to wider physical projection, driver `2e1ed548` to `ef928356`, module `bd1e273c` to `b5ba9462` | TPC-DS | 35.406 s | 34.054 s | 35.666 s | 21/99 |
| Part projection and V9, then add the projected LEFT-join histogram, driver `95a677df` to `170a85c0`, module `3ca431a1` | TPC-H | 1.293 s | 1.179 s | 1.207 s | 9/22 |
| Wider projection with the DATE proof, driver `ef928356` to `76d90632`, module `b5ba9462` | TPC-DS | 34.054 s | 32.839 s | 35.560 s | 21/99 |

The per-query margin is the larger of 20% and 5 ms above PostgreSQL. The overall comparison also requires both Redis suite totals to equal or beat PostgreSQL. The expanded profile is held constant between its baseline and candidate. The canonical profile is a separate historical comparison.

Every complete run published here validated all queries. Independent canonical phases reproduced every Redis, PostgreSQL, and DuckDB result digest. ClickHouse reproduced 480 of 484 digests across phases and passed each result validator. The expanded TPC-H pair reproduced all 88 digests per engine. Expanded TPC-DS reproduced all 396 digests for Redis, PostgreSQL, and DuckDB, and 392 for ClickHouse. All candidate executions passed validation.

TPC-DS Q4 contributes 21.034 s of the canonical PostgreSQL total and 3.154 s of the Redis total. Across the other 98 queries, the same run totals 14.275 s for PostgreSQL and 35.665 s for Redis. The suite total and per-query margin therefore answer different questions in this study.

The wider projection retained all baseline fields and added the columns listed in [the projection audit](wide-tpcds-validation.json). Two tables use 17 fields. The staging drivers and modules differ by one projection-width constant each. All engine result validations passed on both runs. The runs reproduced all 396 Redis, PostgreSQL, and DuckDB digests and 393 ClickHouse digests. Redis met the TPC-DS suite-total target in this profile. Across the 98 queries excluding Q4, Redis totaled 30.813 s and PostgreSQL totaled 14.545 s. The median Redis-to-PostgreSQL query ratio was 4.287×.

The wider phase reduced Q77 from 950.410 ms to 35.778 ms and Q36 from 518.860 ms to 47.339 ms. Q25 returned the same empty result in 271.082 ms, up from 147.873 ms, with twice the scan rows, pages, wire batches, and IPC bytes. The partsupp-profile TPC-H pair reproduced all 88 result digests per engine and passed all 22 query validators.

The last two rows are independent matched suites. Redis beat the sum of PostgreSQL medians in each, and 30 of 121 queries met the per-query margin. The TPC-H pair reproduced all 88 result digests for each of the four engines. The TPC-DS pair reproduced all 396 Redis, PostgreSQL, and DuckDB digests and 392 ClickHouse digests, with all engine results passing validation. Across the 98 DATE-proof queries excluding Q4, Redis totaled 29.610 s and PostgreSQL totaled 14.416 s.

The full TPC-H candidate used projected histograms for Q13 at 30.241 ms versus PostgreSQL at 94.021 ms, and native distinct tuples for Q16 at 99.772 ms versus 47.069 ms. TPC-H Q4 remains the largest gap at 99.668 ms above PostgreSQL. The DATE proof reduced full-suite Q95 from 760.350 ms to 12.342 ms in TPC-DS. Q23 remains the largest TPC-DS gap.

## Targeted controls

Each row uses the same fixture and projection between its Redis control and candidate. Each run checked full results. Timing rows show separate targeted studies from the full matrix.

| Change | Query | Redis control | Redis candidate | PostgreSQL reference |
| --- | --- | ---: | ---: | ---: |
| Prune the build chain before probing facts | TPC-H Q5 | 56.090 ms | 40.670 ms | 25.012 ms |
| Lower a conditional share to a projected native join | TPC-H Q8 | 346.466 ms | 32.465 ms | 36.322 ms |
| Build the customer count histogram from projected keys | TPC-H Q13 | 158.845 ms | 29.421 ms | 84.048 ms |
| Use native integer selectors and reduce distinct join tuples | TPC-H Q16 | 213.960 ms | 98.765 ms | 47.682 ms |
| Preserve correlated part filters in the Search candidates | TPC-H Q19 | 46.419 ms | 36.675 ms | 5.515 ms |
| Activate the native witness on 180 pages | TPC-H Q21 | 139.722 ms | 45.808 ms | 69.095 ms |
| Reuse rolled-up partials and compute deepest groups inside Arrow | TPC-DS Q67 | 941.411 ms | 398.614 ms | 233.443 ms |
| Reuse an identical grouped derived input | TPC-DS Q65 | 632.888 ms | 325.553 ms | 74.432 ms |
| Prune irrelevant years inside the set operation | TPC-DS Q75 | 1,842.000 ms | 1,004.128 ms | 158.883 ms |
| Merge fixed-width anti-join groups directly | TPC-DS Q78 | 993.947 ms | 613.981 ms | 389.852 ms |
| Share a pinned empty-input proof | TPC-DS Q88 | 801.125 ms | 28.893 ms | 36.871 ms |
| Prove the filtered dimension empty before running subqueries | TPC-DS Q95 | 781.848 ms | 12.483 ms | 2.310 ms |
| Build exact joined EXISTS key sets | TPC-DS Q35 | 1,040.327 ms | 537.107 ms | 102.120 ms |
| Apply the proven EXISTS keys before joining customer inputs | TPC-DS Q35 | 529.129 ms | 207.820 ms | 100.863 ms |

Q77 used five native table joins and one managed star reduction after the profile added the requested sales and returns columns. It fetched the same 10 rows in 33.659 ms on Redis and 28.263 ms on PostgreSQL. The projection differed from the full-suite profile in the table above.

The Q4 Search witness variant returned identical results but increased the Redis median from 105.374 ms to 145.342 ms. The projected Q13 histogram still declined on the full fixture. Both experiments remain outside the full candidate. Q67 used the native projected path in its isolated control. The expanded full candidate attempted that path and fell back, taking 958 ms on Q67.

## PostgreSQL plan observations

The captured plans narrow inputs before expensive work. TPC-H Q4 uses a bitmap index filter and a semi-join. TPC-DS Q23 uses selective index access, hash joins, memoization, and parallel reads. Q78 uses anti-joins, gather merges, and incremental sort. PostgreSQL 18 also brought asynchronous sequential and bitmap reads and improved hash-join and grouping execution. The captured TPC-DS examples used warm shared buffers, so the measurements do not attribute their gaps to asynchronous I/O. [PostgreSQL 18 release notes](https://www.postgresql.org/docs/18/release-18.html)

## Five priorities for the driver and module

1. **Check the most selective input first.** A pinned empty-dimension proof eliminated most of Q95's work. Keep using measured shape and key statistics to choose the fact probe and lookup order. [PostgreSQL planning examples](https://www.postgresql.org/docs/18/using-explain.html)
2. **Batch correlated work into exact existence checks.** Build and reuse key sets for correlated EXISTS and anti-joins. Q21 uses one native witness plan across 180 pages, and Q35 builds three key sets before evaluating outer rows.
3. **Return groups and partial aggregates.** Push supported joins and reductions into Arrow, then send the surviving groups to the driver. The Q67 isolated control shows the benefit and the expanded run shows why successful native admission needs a receipt.
4. **Reuse aggregate work and push filters inside derived queries.** Merge rollup subtotal states and retain a global DISTINCT when moving necessary predicates into its input branches. Q75's same-host comparison proves the year predicate's effect.
5. **Use typed keys and compact accumulators.** Use fixed-width membership keys and group states while preserving exact SQL results. Q78 reduced driver allocation from 823 MB to 465 MB with the same five wire batches.

Per-query timing summaries and aggregate validation counts accompany this report. The [round-one report](https://github.com/redis/redis-adbc-driver/pull/1028) contains the original benchmark and first set of changes.
