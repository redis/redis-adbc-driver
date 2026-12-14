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
| Production wide projection using PUT.V2, driver `76d90632` to `5c0738b2`, module `b5ba9462` to `723ebc15` | TPC-DS | 32.839 s | 32.354 s | 35.559 s | 21/99 |
| Native positive semijoin, driver `170a85c0` to `038d0168`, module `3ca431a1` to `17c416d1` | TPC-H | 1.179 s | 1.056 s | 1.146 s | 10/22 |
| Merged driver with compact joined set arms, driver `5c0738b2` to `e3c12e31`, module `723ebc15` to `8646605e` | TPC-DS | 32.354 s | 29.810 s | 35.431 s | 23/99 |
| Expanded projection, same-fixture six-gate comparison, driver `3f650e04`, module `1bbd3a35` | TPC-DS | 30.471 s | 26.809 s | 35.528 s | 24/99 |
| Same-fixture compact DISTINCT and partial memo, driver `afb914cc`, module `17c416d1` | TPC-H | 1.090 s | 1.054 s | 1.204 s | 10/22 |
| Same-fixture native UNION reductions, driver `1dc35cef`, module `1bbd3a35` | TPC-DS | 26.681 s | 24.670 s | 35.591 s | 26/99 |
| Same-fixture batched catalog checks, driver `f9bbc554`, module `13918162` | TPC-H | 1.026 s | 1.019 s | 1.166 s | 10/22 |
| Same-fixture wider projection and integer SUM pivots, driver `92dbdda1`, module `647dd7b5` | TPC-DS | 24.116 s | 22.932 s | 35.159 s | 27/99 |
| Filtered membership enabled in both cells, with a buffered lease completion switch, driver `9c0edadc`, module `13918162` | TPC-H | 0.984 s | 0.981 s | 1.158 s | 11/22 |
| Positive membership bitmap and bounded Search estimates, driver `742154b5`, module `2a2802c4` | TPC-H | 1.007 s | 0.967 s | 1.175 s | 11/22 |
| Complete capped candidate reads and filtered materialized maximum, driver `c7a82ea1`, module `2a2802c4` | TPC-H | 0.968 s | 0.954 s | 1.174 s | 12/22 |
| Same-fixture rollup, sales and returns, and integer range reductions, driver `122ff77f`, module `2ca6edc0` | TPC-DS | 24.170 s | 23.022 s | 35.552 s | 28/99 |
| Release abandoned native table join plans, driver `cebe5f6a`, module `1997037c` | TPC-DS | 21.117 s | 19.780 s | 35.538 s | 31/99 |
| Native local integer disjunctions, driver `3b966cf0`, module `75189172` | TPC-DS | 19.649 s | 19.040 s | 35.597 s | 32/99 |

The per-query margin is the larger of 20% and 5 ms above PostgreSQL. The overall comparison also requires both Redis suite totals to equal or beat PostgreSQL. The expanded profile is held constant between its baseline and candidate. The canonical profile is a separate historical comparison.

Every complete run published here validated all queries. Independent canonical phases reproduced every Redis, PostgreSQL, and DuckDB result digest. ClickHouse reproduced 480 of 484 digests across phases and passed each result validator. The expanded TPC-H pair reproduced all 88 digests per engine. Expanded TPC-DS reproduced all 396 digests for Redis, PostgreSQL, and DuckDB, and 392 for ClickHouse. All candidate executions passed validation.

TPC-DS Q4 contributes 21.034 s of the canonical PostgreSQL total and 3.154 s of the Redis total. Across the other 98 queries, the same run totals 14.275 s for PostgreSQL and 35.665 s for Redis. The suite total and per-query margin therefore answer different questions in this study.

The wider projection retained all baseline fields and added the columns listed in [the projection audit](wide-tpcds-validation.json). Two tables use 17 fields. The staging drivers and modules differ by one projection-width constant each. All engine result validations passed on both runs. The runs reproduced all 396 Redis, PostgreSQL, and DuckDB digests and 393 ClickHouse digests. Redis met the TPC-DS suite-total target in this profile. Across the 98 queries excluding Q4, Redis totaled 30.813 s and PostgreSQL totaled 14.545 s. The median Redis-to-PostgreSQL query ratio was 4.287×.

The wider phase reduced Q77 from 950.410 ms to 35.778 ms and Q36 from 518.860 ms to 47.339 ms. Q25 returned the same empty result in 271.082 ms, up from 147.873 ms, with twice the scan rows, pages, wire batches, and IPC bytes. The partsupp-profile TPC-H pair reproduced all 88 result digests per engine and passed all 22 query validators.

The latest full run for each suite beat the PostgreSQL total. Across those runs, 44 of 121 queries met the per-query margin. The TPC-H histogram pair reproduced all 88 result digests for each of the four engines. The wider DATE-proof pair reproduced all 396 Redis, PostgreSQL, and DuckDB digests and 392 ClickHouse digests, with all engine results passing validation. Across the 98 DATE-proof queries excluding Q4, Redis totaled 29.610 s and PostgreSQL totaled 14.416 s.

In the production PUT.V2 run, Redis advertised the versioned write command and loaded the same physical projection as the DATE-proof control. The full run preserved all 396 Redis, PostgreSQL, and DuckDB result digests and 393 of 396 ClickHouse digests. All 99 queries passed all four validators. The independently generated DuckDB database files had different byte hashes, with the same source table row counts, SQL manifest, and harness hashes. The projection hash and exact counts are in the [validation record](put-v2-tpcds-validation.json), with the [timing CSV](put-v2-tpcds-timings.csv).

The production candidate combined the Q25 preflight, Q35 input demand, Q65 grouped-input reuse, and both Q75 set optimizations. Q25 improved from 270.302 ms to 147.625 ms, Q35 from 522.595 ms to 211.915 ms, and Q65 from 642.838 ms to 339.654 ms. Across the 98 queries excluding Q4, Redis totaled 29.108 s and PostgreSQL totaled 14.502 s. The median query ratio was 4.045×. [Driver PUT.V2 PR](https://github.com/redis/redis-adbc-driver/pull/1048), [module PUT.V2 PR](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/65)

The next TPC-DS run used the merged driver through #1052 and enabled compact joined set arms. The physical projection, timing harness, and module binary hash matched the production control. Both phases passed all 99 query validators. Redis, PostgreSQL, and DuckDB reproduced all 396 result digests each, and ClickHouse reproduced 392. The candidate added a logical digest manifest for all 24 source tables. Q38 improved from 979.166 ms to 74.596 ms and Q87 from 975.614 ms to 81.510 ms, each with three native compact arms. Across the 98 queries excluding Q4, Redis totaled 26.599 s and PostgreSQL totaled 14.156 s. The median query ratio was 3.736×. [Validation record](merged-compact-tpcds-validation.json), [timing CSV](merged-compact-tpcds-timings.csv), [compact joined set PR](https://github.com/redis/redis-adbc-driver/pull/1052)

The expanded TPC-DS pair ran both settings on one loaded fixture, with identical source database bytes, SQL, timing harness, physical projection, and module binary hash. The supplemental Arrow IPC fingerprints matched for 13 of 24 tables. A Python parsing error halted the canonical recheck. The six paired switches covered the Q23 reductions, Q43 pivot, Q47/Q57 disjoint branches, Q48 local joins, and Q83 native DATE memberships. Q23 fell from 2,154.687 ms to 573.490 ms, Q43 from 626.514 ms to 17.250 ms, and Q83 from 793.779 ms to 38.360 ms. All 396 Redis, PostgreSQL, and DuckDB digests reproduced, and ClickHouse reproduced 392 with all executions validated. Across the 98 queries excluding Q4, Redis totaled 23.561 s and PostgreSQL totaled 14.407 s. The median query ratio was 3.131×. [Validation record](expanded-paired-tpcds-validation.json), [timing CSV](expanded-paired-tpcds-timings.csv)

The TPC-H histogram candidate used projected histograms for Q13 at 30.241 ms versus PostgreSQL at 94.021 ms, and native distinct tuples for Q16 at 99.772 ms versus 47.069 ms. In the subsequent full TPC-H run, Q4 used a native positive semijoin and fell from 118.204 ms to 57.147 ms, versus 16.625 ms for PostgreSQL. That run reproduced all 88 result digests per engine. Its largest absolute gaps were Q16 at 49.152 ms above PostgreSQL, Q19 at 45.694 ms, and Q4 at 40.522 ms. Q19 reduced compute rows and raw IPC while absolute time rose across the two full driver revisions. [Validation record](native-positive-tpch-validation.json), [timing CSV](native-positive-tpch-timings.csv), [driver semijoin PR](https://github.com/redis/redis-adbc-driver/pull/1059), [module semijoin PR](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/66)

The same-fixture TPC-H pair used identical driver and module builds, the same projected fields, and the same physical source file. All eight source table fingerprints and all 88 query result digests per engine matched. Q16 improved from 98.098 ms to 65.337 ms and Q10 from 79.956 ms to 77.084 ms. The combined Redis suite time fell to 1.054 s. Ten queries still met the margin, and the median query ratio moved from 1.252× to 1.295×. In a separate one-read-per-setting diagnostic, Q16's native partial consumption went from 27.061 ms to 5.518 ms with the same native frames, partial rows, and exact SQL result. [Validation record](compact-memo-paired-tpch-validation.json), [timing CSV](compact-memo-paired-tpch-timings.csv), [Q10 driver PR](https://github.com/redis/redis-adbc-driver/pull/1063), [Q16 driver PR](https://github.com/redis/redis-adbc-driver/pull/1065)

The same-fixture TPC-DS UNION pair kept the previous six switches enabled and toggled only the Q14 average and Q75 operand reductions. The driver and module binaries matched, as did canonical source values and schemas for all 24 tables. All 99 queries passed every validator. Redis, PostgreSQL and DuckDB reproduced all 396 result digests each, and ClickHouse reproduced 393. Q14 fell from 1,853.280 ms to 425.300 ms and Q75 from 998.284 ms to 315.833 ms. Q14 and Q36 moved within the margin. Across the 98 queries excluding Q4, Redis took 21.397 s versus 14.527 s for PostgreSQL. The median query ratio was 2.968×. [Validation record](projected-union-paired-tpcds-validation.json), [timing CSV](projected-union-paired-tpcds-timings.csv), [Q14 driver PR](https://github.com/redis/redis-adbc-driver/pull/1064), [Q75 driver PR](https://github.com/redis/redis-adbc-driver/pull/1067)

Q67 attempted the projected native join and fell back on each of the four executions in both TPC-DS settings. The candidate median was 949.491 ms with 74 wire batches. Two exact reads after the suite used one V4 plan and three wire batches each on the same loaded fixture and driver.

The catalog-check pair reproduced all 88 result digests per engine, with matching canonical values and schemas for all eight TPC-H tables. The two switches cut the total from 1.026 s to 1.019 s and kept 10 queries within margin. Separate checks confirmed that Q5's readiness pipelines fell from six to one, and its bucket and descriptor pipelines each fell from six to one. Q19 still took 50.948 ms versus PostgreSQL's 5.586 ms. [Validation record](catalog-proof-paired-tpch-validation.json), [timing CSV](catalog-proof-paired-tpch-timings.csv)

The wider TPC-DS pair held the shared-buffer module and projection constant and toggled only the integer SUM pivots. Canonical values and schemas matched for all 24 tables, and both settings passed all 99 validators per engine. Q66 used both native pivots in every candidate execution and fell from 488.701 ms to 37.197 ms, versus 36.798 ms on PostgreSQL. It was the additional query to meet the margin. Q67 fell back in all four control executions and used V4 in all four candidate executions, taking 421.498 ms versus 883.397 ms in the control. The next pair records native refusal categories to identify the cause. Across the 98 queries excluding Q4, Redis took 19.703 s versus 14.150 s for PostgreSQL. The median query ratio was 2.705×. [Validation record](integer-pivot-paired-tpcds-validation.json), [timing CSV](integer-pivot-paired-tpcds-timings.csv), [Q66 driver PR](https://github.com/redis/redis-adbc-driver/pull/1066)

The TPC-H buffered snapshot completion pair kept filtered membership and batched catalog checks enabled in both cells. The enabled setting acknowledged one combined lease operation in all 88 executions and cut the Redis sum of medians by 3.173 ms. Both settings validated all 22 queries, reproduced all 88 result digests per engine, and had 11 queries within the margin. The candidate measured Q16 at 56.891 ms versus PostgreSQL's 46.202 ms. [Validation record](buffered-finish-paired-tpch-validation.json), [timing CSV](buffered-finish-paired-tpch-timings.csv)

The next TPC-DS pair toggled only Q22, Q80 and Q99. Both settings used one loaded fixture, identical binaries, and matching canonical values and schemas across all 24 source tables. All 99 queries passed the four validators. Q22 fell from 334.030 ms to 48.871 ms, Q80 from 604.702 ms to 42.738 ms, and Q99 from 373.874 ms to 26.877 ms. All three moved within the margin. Across the 98 queries excluding Q4, Redis totaled 19.766 s versus 14.416 s for PostgreSQL. The median query ratio was 2.618×. [Validation record](rollup-return-range-paired-tpcds-validation.json), [timing CSV](rollup-return-range-paired-tpcds-timings.csv)

Q66 and Q67 received prepare-unavailable on all four executions in both settings and used their exact fallback. In a separate sequence on that fixture, each query initially used V4. Four consecutive Q65 executions then hit the driver group budget, after which Q66 and Q67 both received prepare-unavailable with identical result digests. Two subsequent live Go checks for Q22 and Q80 failed to activate their native paths in that state. Their earlier independently scoped live checks passed. The next paired run exercises explicit release of acknowledged handles after a failed join.

The DATE proof reduced full-suite Q95 from 760.350 ms to 12.342 ms in TPC-DS. Q23 remains the largest TPC-DS gap in the production run.

The next TPC-H pair held buffered terminal completion and filtered Q16 membership enabled. Q4 fell from 58.808 ms to 44.066 ms with the bitmap, and Q19 fell from 51.639 ms to 16.976 ms with two capped advisory counts. PostgreSQL took 17.392 ms and 5.749 ms for those queries. Both settings recorded all 88 terminal acknowledgements and all 88 result digests for each of the four validators. All eight canonical source tables matched. Equal-scale decimal comparison was enabled throughout this pair. [Validation record](bitmap-bounded-estimates-paired-tpch-validation.json), [timing CSV](bitmap-bounded-estimates-paired-tpch-timings.csv)

The acknowledged-release TPC-DS pair changed only plan release on the same loaded fixture, with matching canonical hashes for all 24 tables. Each full phase began after 31 seconds without queries. Q59 and Q65 still hit the driver group budget once per read, and each enabled read released one retained handle. Q62, Q66, Q67 and Q69 had no subsequent prepare refusals. Their Redis medians moved from 218.392 to 20.919 ms, 499.453 to 40.092 ms, 906.515 to 422.166 ms, and 298.997 to 127.725 ms, respectively. Q62 and Q66 moved within the margin. All 99 queries passed every validator. Across the 98 queries excluding Q4, Redis totaled 16.536 s versus 14.460 s for PostgreSQL. The median query ratio was 2.318×. [Validation record](acknowledged-plan-release-paired-tpcds-validation.json), [timing CSV](acknowledged-plan-release-paired-tpcds-timings.csv), [driver PR](https://github.com/redis/redis-adbc-driver/pull/1080), [module PR](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/77)

The latest TPC-H pair enabled complete small Search reads and applied the maximum-revenue filter before the supplier fetch. Q15 fell from 25.496 to 16.550 ms, compared with 19.199 ms on PostgreSQL. It moved within margin and fetched one supplier row. Q19 fell from 17.156 to 11.726 ms compared with 5.696 ms on PostgreSQL, leaving a 1.030 ms gap to the margin. Both settings had matching digests for all 88 results per engine and all eight canonical input tables. Thirteen focused Go checks passed. [Validation record](complete-candidates-materialized-max-paired-tpch-validation.json), [timing CSV](complete-candidates-materialized-max-paired-tpch-timings.csv)

The full V12 TPC-DS pair held acknowledged plan release enabled and toggled only local integer disjunctions. Q46 fell from 392.545 ms to 69.545 ms and Q79 from 283.617 ms to 42.769 ms. Both used V12 on every enabled read. Q79 crossed the per-query margin. Q97 moved just outside the margin at 67.001 ms versus 54.964 ms on PostgreSQL, with the same compact work in both settings. All 99 queries and 24 canonical source tables validated. The median query ratio was 2.129×. Across the 98 queries excluding Q4, Redis took 15.822 s versus 14.284 s for PostgreSQL. [Validation record](local-integer-or-paired-tpcds-validation.json), [timing CSV](local-integer-or-paired-tpcds-timings.csv)

## Targeted controls

Each row uses the same fixture and projection between its Redis control and candidate. Each run checked full results. Timing rows show separate targeted studies from the full matrix.

| Change | Query | Redis control | Redis candidate | PostgreSQL reference |
| --- | --- | ---: | ---: | ---: |
| Prune the build chain before probing facts | TPC-H Q5 | 56.090 ms | 40.670 ms | 25.012 ms |
| Reduce positive semijoin matches inside Arrow | TPC-H Q4 | 106.552 ms | 59.872 ms | 17.585 ms |
| Lower a conditional share to a projected native join | TPC-H Q8 | 346.466 ms | 32.465 ms | 36.322 ms |
| Build the customer count histogram from projected keys | TPC-H Q13 | 158.845 ms | 29.421 ms | 84.048 ms |
| Use native integer selectors and reduce distinct join tuples | TPC-H Q16 | 213.960 ms | 98.765 ms | 47.682 ms |
| Preserve correlated part filters in the Search candidates | TPC-H Q19 | 46.419 ms | 36.675 ms | 5.515 ms |
| Activate the native witness on 180 pages | TPC-H Q21 | 139.722 ms | 45.808 ms | 69.095 ms |
| Reuse rolled-up partials and compute deepest groups inside Arrow | TPC-DS Q67 | 941.411 ms | 398.614 ms | 233.443 ms |
| Reuse an identical grouped derived input | TPC-DS Q65 | 632.888 ms | 325.553 ms | 74.432 ms |
| Use compact decimal state for a shared grouped input | TPC-DS Q65 | 326.735 ms | 32.164 ms | 74.331 ms |
| Prune irrelevant years inside the set operation | TPC-DS Q75 | 1,842.000 ms | 1,004.128 ms | 158.883 ms |
| Merge fixed-width anti-join groups directly | TPC-DS Q78 | 993.947 ms | 613.981 ms | 389.852 ms |
| Share a pinned empty-input proof | TPC-DS Q88 | 801.125 ms | 28.893 ms | 36.871 ms |
| Prove the filtered dimension empty before running subqueries | TPC-DS Q95 | 781.848 ms | 12.483 ms | 2.310 ms |
| Build exact joined EXISTS key sets | TPC-DS Q35 | 1,040.327 ms | 537.107 ms | 102.120 ms |
| Apply the proven EXISTS keys before joining customer inputs | TPC-DS Q35 | 529.129 ms | 207.820 ms | 100.863 ms |
| Reject unsupported composite star probes before reading dimensions | TPC-DS Q25 | 262.632 ms | 144.078 ms | 62.568 ms |
| Reduce joined set arms to distinct native key pairs | TPC-DS Q38 | 940.806 ms | 72.983 ms | 149.341 ms |
| Reduce joined set arms to distinct native key pairs | TPC-DS Q87 | 948.006 ms | 77.978 ms | 151.107 ms |
| Group once by weekday and pivot the conditional sums | TPC-DS Q43 | 630.089 ms | 18.159 ms | 33.931 ms |
| Run disjoint years as native grouped branches | TPC-DS Q47 | 628.763 ms | 310.619 ms | 132.741 ms |
| Run disjoint years as native grouped branches | TPC-DS Q57 | 440.268 ms | 249.092 ms | 84.367 ms |
| Apply bounded DATE membership in native multiway joins | TPC-DS Q83 | 776.726 ms | 39.251 ms | 22.946 ms |
| Reduce frequent-item and customer inputs inside Arrow | TPC-DS Q23 | 2,170.012 ms | 578.765 ms | 347.057 ms |
| Apply necessary relation-local disjunctions before the join | TPC-DS Q48 | 434.546 ms | 331.569 ms | 48.258 ms |
| Merge exact sums and non-NULL counts from native UNION ALL branches | TPC-DS Q14 | 1,801.755 ms | 408.730 ms | 1,088.093 ms |
| Memoize exact repeated Arrow partial groups | TPC-H Q10 | 77.396 ms | 72.243 ms | 46.209 ms |
| Count distinct keys directly from projected native batches | TPC-H Q16 | 95.792 ms | 65.264 ms | 47.098 ms |
| Group months once and pivot two exact sums | TPC-DS Q66 | 477.976 ms | 37.950 ms | 39.924 ms |
| Run the same pivots on the wider profile with shared retained IPC buffers | TPC-DS Q66 | 465.824 ms | 38.504 ms | 38.188 ms |
| Project native join operands before one global DISTINCT | TPC-DS Q75 | 990.946 ms | 314.548 ms | 161.763 ms |
| Filter dates before the composite LEFT join and merge four exact sums | TPC-DS Q80 | 607.221 ms | 40.213 ms | 45.955 ms |
| Merge exact AVG sums and counts through prefix rollup | TPC-DS Q22 | 347.063 ms | 49.717 ms | 58.922 ms |
| Evaluate exact integer ranges and group before warehouse prefix merging | TPC-DS Q99 | 377.286 ms | 20.242 ms | 32.579 ms |
| Reduce the selective customer joins before counting 26 matching dimension keys | TPC-DS Q84 | 425.542 ms | 15.290 ms | 4.824 ms |
| Factor repeated integer predicates before native grouped CTE reads | TPC-DS Q31 | 655.871 ms | 39.904 ms | 354.159 ms |
| Intersect two exact integer key sets for full join counts | TPC-DS Q97 | 443.494 ms | 72.744 ms | 57.284 ms |
| Probe the smaller exact integer key set | TPC-DS Q97 | 68.803 ms | 67.039 ms | 57.937 ms |
| Skip absent keys in the native positive semijoin using a bounded exact bitmap | TPC-H Q4 | 58.532 ms | 44.574 ms | 16.600 ms |
| Compare equal-scale fixed decimal coefficients directly | TPC-H Q11 | 49.471 ms | 44.183 ms | 16.287 ms |
| Bound advisory Search counts for a skewed pinned join | TPC-H Q19 | 52.498 ms | 17.246 ms | 5.767 ms |
| Fetch complete candidate sets with two capped Search reads | TPC-H Q19 | 17.009 ms | 12.470 ms | 5.688 ms |
| Narrow supplier reads with the materialized maximum | TPC-H Q15 | 27.112 ms | 17.785 ms | 19.233 ms |
| Evaluate two positive local integer disjunctions on native join inputs | TPC-DS Q46 | 395.330 ms | 66.927 ms | 42.090 ms |
| Evaluate a positive local integer disjunction on native join inputs | TPC-DS Q79 | 280.745 ms | 41.521 ms | 37.043 ms |
| Match cross-table predicate alternatives inside one native join | TPC-DS Q13 | 326.084 ms | 25.594 ms | 40.018 ms |
| Match cross-table predicate alternatives inside one native join | TPC-DS Q48 | 433.608 ms | 22.584 ms | 46.437 ms |
| Match opposite-country alternatives inside one native join | TPC-H Q7 | 81.584 ms | 50.339 ms | 66.423 ms |
| Reuse the completed join for a correlated average | TPC-H Q17 | 31.300 ms | 23.689 ms | 13.285 ms |
| Send both advisory Search samples in one pipeline | TPC-H Q19 | 11.768 ms | 11.732 ms | 5.582 ms |
| Defer sequence reads until complete Search candidates need fallback | TPC-H Q19 | 12.097 ms | 11.870 ms | 5.877 ms |
| Remove NULL keys before exact prefix rollup finalization | TPC-DS Q70 | 411.085 ms | 411.417 ms | 62.598 ms |
| Try a typed slot for direct AVG and COUNT DISTINCT | TPC-DS Q28 | 327.788 ms | 328.407 ms | 132.917 ms |
| Scan one retained Arrow projection for six exact decimal reductions | TPC-DS Q28 | 320.599 ms | 13.169 ms | 129.518 ms |
| Share one exact native SUM between the output and ranking | TPC-DS Q70 | 407.135 ms | 17.027 ms | 68.761 ms |
| Verify the third join key before evaluating native delay groups | TPC-DS Q50 | 252.668 ms | 41.912 ms | 15.135 ms |
| Retain bounded rank groups and all ties | TPC-DS Q67 | 428.750 ms | 296.785 ms | 246.137 ms |

Q77 used five native table joins and one managed star reduction after the profile added the requested sales and returns columns. It fetched the same 10 rows in 33.659 ms on Redis and 28.263 ms on PostgreSQL. The projection differed from the full-suite profile in the table above.

Q25's composite-key preflight cut compute pages from 12 to six and wire batches from 16 to eight. Q36 and Q70 matched their control results and scan work with no preflight skips. Q38 and Q87 used three native compact arms each and went from 115 wire batches to five. Q43 used the same two added physical fields in both toggles, the weekday label and store GMT offset. Its wire batches fell from 29 to two, and the dedicated integration test covered NULL measures and unrequested or NULL labels. [Q25 driver PR](https://github.com/redis/redis-adbc-driver/pull/1051), [Q38/Q87 driver PR](https://github.com/redis/redis-adbc-driver/pull/1052), [Q43 driver PR](https://github.com/redis/redis-adbc-driver/pull/1054)

The Q4 Search witness variant returned identical results and increased the Redis median from 105.374 ms to 145.342 ms. The original projected Q13 histogram declined on the earlier expanded full fixture. The later Q13 candidate in the full-suite table uses a corrected derived-input binding. Q67 used the native projected path in its isolated control. The expanded full candidate attempted that path and fell back, taking 958 ms on Q67.

Q23 returned identical full-query results across four feature combinations on the same host. The frequent-items candidate reduced raw Arrow IPC from 69.98 MB to 46.26 MB, with a Redis median of 2.150 s versus a 2.146 s control and 0.329 s for PostgreSQL. The widened singleton reduction accelerated the standalone best-customer component and declined inside the full query. Both candidates remain experimental. The Q83 DATE rewrite lowered all three memberships and preserved all six rows, with 758.676 ms off, 753.032 ms on, and 21.829 ms for PostgreSQL. Its native plan count and scan work were identical across toggles.

The later Q83 V10 study enabled DATE lowering in both toggles and activated three native plans. It returned the same six rows and reduced Arrow IPC from 15,965,880 bytes to 17,136 bytes, with 43 wire batches dropping to nine. The Q47 and Q57 studies each used three native grouped branches with the same 100 rows. The native branches reduced their wire batches from 74 to four and from 13 to four, respectively. [V10 driver PR](https://github.com/redis/redis-adbc-driver/pull/1061), [V10 module PR](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/71), [disjoint grouped branches PR](https://github.com/redis/redis-adbc-driver/pull/1060)

Q66 first ran with a narrow projection after the initial wider fixture reached the Arrow segment memory limit while loading `web_sales`. The shared-buffer module at `72119536` loaded all 24 tables with that wider projection under the same 256 MiB limit. The wider profile reproduced the same Q66 result digest across four engines, enabled both channel pivots, and cut wire batches from 684 to three and Go allocations from 155.413 MB to 17.455 MB. Both timing cells used the same shared-buffer module. Four focused Go tests passed, including NULL values and fallback on speculative numeric overflow. [Q66 driver PR](https://github.com/redis/redis-adbc-driver/pull/1066), [shared-buffer module PR](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/72)

Q75 used three native operand branches with its existing shared DISTINCT and year filtering enabled in both settings. All 23 output rows matched. Arrow IPC fell from 11.662 MB to 0.284 MB, and wire batches fell from 40 to 15. The dedicated fixture verified the global DISTINCT result and fallback when the qualifying dimension value varies. [Q75 driver PR](https://github.com/redis/redis-adbc-driver/pull/1067)

Q80 used the same narrow projection and loaded data in all four paired reads. The candidate reduced each of three sales and returns arms inside Arrow, then evaluated the original UNION ALL, ROLLUP and ordering in the driver. All 100 rows matched, wire batches fell from 47 to three, and raw Arrow IPC fell from 9.686 MB to zero. Three focused Go tests covered duplicate matches and NULLs, fixed decimal sums, and the live SQL result. [Q80 driver PR](https://github.com/redis/redis-adbc-driver/pull/1068)

The Q22 side study reused the wider Q66 fixture. All 100 rows matched, and a native plan cut wire batches from 14 to five and raw Arrow IPC from 7.249 MB to zero. Q99 grouped five checked ship-delay indicators inside Arrow on a five-table narrow projection. All six rows matched, wire batches fell from 15 to two, and Arrow IPC fell from 4,517,672 bytes to 4,296 bytes. Dedicated focused tests passed for both queries. [Q22 driver PR](https://github.com/redis/redis-adbc-driver/pull/1070), [Q99 driver PR](https://github.com/redis/redis-adbc-driver/pull/1069), [Q99 module PR](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/73)

The Q84 control and candidate used the same six-table projection. The candidate found 26 keys after filtering the customer side, fetched exact duplicate counts, and preserved all four rows. Raw Arrow IPC went from 3.860 MB to zero, and the dedicated live test covered duplicate matches, NULLs, missing keys, ordering and pagination. [Q84 driver PR](https://github.com/redis/redis-adbc-driver/pull/1071)

A later Q84 control held the seven range-count commands fixed and sent them in two exchanges. Both settings used the same source projection and returned the same four rows. The Redis median changed from 15.432 ms to 14.737 ms, with PostgreSQL at 4.902 ms.

Q31 used two native grouped joins after the exact year and quarter predicates were factored. With the same four-table projection in both settings, the three rows matched, and wire batches fell from 39 to three. Arrow IPC fell from 7.231 MB to zero and dedicated focused Go tests passed. [Q31 driver PR](https://github.com/redis/redis-adbc-driver/pull/1073)

Q97 retained both native grouped joins and counted the intersection of 83,416 typed input keys without expanding joined rows. The result and three wire batches matched between settings. Driver allocations fell from 273.504 MB to 24.549 MB. Dedicated Go tests covered NULLs in both key positions, exact empty results, and fallback. [Q97 driver PR](https://github.com/redis/redis-adbc-driver/pull/1074)

Q97's smaller-set experiment kept 83,416 typed keys, two native plans, and five wire batches in both settings. Hash lookups fell from 54,317 to 28,367. Both settings were within the per-query margin on that fixture. The result matched all four validators and all 24 canonical tables checked. Four focused Go tests passed. [Targeted validation record](smaller-set-probe-targeted-tpcds-validation.json), [Q97 driver PR](https://github.com/redis/redis-adbc-driver/pull/1092)

The scoped Q65 pair reused the grouped input in both settings. Compact decimal state carried 1,605 groups and avoided the driver group-budget fallback. Wire batches fell from 78 to four, and projected IPC fell from 8,660,800 to 1,224 bytes. The empty result matched all four validators and all 24 canonical tables matched. Four focused Go tests passed. [Targeted validation record](compact-decimal-shared-group-targeted-tpcds-validation.json), [Q65 driver PR](https://github.com/redis/redis-adbc-driver/pull/1093)

A separate TPC-H Q16 control kept both catalog settings enabled and toggled only the filtered key read. Redis took 67.611 ms before and 60.867 ms after. All 2,762 rows matched, with wire batches falling from six to three and raw Arrow IPC falling from 192,544 to 392 bytes. Dedicated Go and Rust tests verified nullable keys and duplicates. [Q16 filtered membership driver PR](https://github.com/redis/redis-adbc-driver/pull/1072), [Q16 module PR](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/74)

The exact Q4 bitmap used the same loaded TPC-H fixture and the V1 execution protocol in both settings. The V2 prepare admitted a 74,968-byte bitmap. All five rows matched, both settings used seven wire batches, and dedicated Go and Rust tests passed. [Q4 bitmap driver PR](https://github.com/redis/redis-adbc-driver/pull/1075), [Q4 bitmap module PR](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/75)

An untimed Q19 diagnostic on that loaded fixture matched PostgreSQL's exact decimal result. One Search count used to order joins took 34.074 ms during the 51.966 ms observation. The second count took 0.759 ms and Arrow requests took 0.666 ms. Twelve candidate-window exchanges took 0.336 to 1.654 ms each. The statement fetched 67 Arrow compute rows and 14,288 bytes of projected IPC.

In a dedicated paired Q19 run, both planner probes used the same Search command, index, predicate and principal as the original counts. Each bounded probe discarded its sample. The exact candidate scans were unchanged, with 67 Arrow compute rows, 14,288 IPC bytes and two Arrow exchanges in both settings. The result matched all four validators and all eight source tables matched. Five focused Go checks passed. [Targeted validation record](bounded-estimates-integer-or-targeted-validation.json), [Q19 driver PR](https://github.com/redis/redis-adbc-driver/pull/1078)

The next Q19 pair kept capped estimates enabled in both settings. The candidate replaced pagination with two complete candidate replies, leaving 67 exact Arrow compute rows, 14,288 IPC bytes, and two Arrow exchanges. All four validators and all eight source tables matched. Six dedicated Go checks passed. [Targeted validation record](complete-candidates-materialized-max-targeted-tpch-validation.json), [Complete candidate driver PR](https://github.com/redis/redis-adbc-driver/pull/1079)

A separate Q15 pair materialized the original revenue grouping and applied its exact maximum before the supplier read. It selected one supplier key, fetched one row instead of 1,000, and reduced Arrow IPC from 193,248 bytes to 1,736. Both settings returned the same supplier and used three wire batches. Two dedicated Go tests covered ties, duplicates, NULLs, and bounded fallback. [Targeted validation record](complete-candidates-materialized-max-targeted-tpch-validation.json), [Q15 driver PR](https://github.com/redis/redis-adbc-driver/pull/1081)

Q46 and Q79 used one V12 grouped plan each, with two local integer OR groups for Q46 and one for Q79. Arrow IPC fell from 4.444 MB to 0.277 MB for Q46 and from 2.593 MB to 0.109 MB for Q79. All four result validators and all 24 source-table checks agreed. Dedicated Go and Rust tests exercised NULL semantics, fixed selector bounds and native SQL binding. Q79 met the per-query margin in the scoped run. The full-suite comparison is pending. [Targeted validation record](bounded-estimates-integer-or-targeted-validation.json), [V12 driver PR](https://github.com/redis/redis-adbc-driver/pull/1077), [V12 module PR](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/76)

Q28 returned the same row across all four validators and all 24 canonical source checks matched. The typed slot stayed inactive in both settings. Both used six batches and processed 19,890 candidate rows, with 3.075 MB of Arrow IPC. The experimental route remains outside the cumulative build.

V13 tested Q13 and Q48 on the same six-table projection with all 24 canonical source tables checked. Each query used one native plan with two groups of predicate alternatives and returned the same single row across four validators. Wire batches fell from 52 to two for Q13 and from 54 to two for Q48. Both candidates fetched zero raw Arrow IPC. An initial build failed at an existing positive-semijoin call. The corrected build used the same dedicated host and generated all recorded timing samples. Focused Go and Arm64 Rust tests passed. [Targeted validation record](mixed-where-arms-targeted-tpcds-validation.json), [V13 driver PR](https://github.com/redis/redis-adbc-driver/pull/1082), [V13 module PR](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/78)

A dedicated TPC-H Q7 pair held the eight-table projection and the existing disjoint join path constant. Enabling V13 combined the two country alternatives into one native plan and returned the same four rows across all four validators. Build and probe pages each fell by half and wire batches fell from 16 to eight. Four focused Go tests passed. [Targeted validation record](mixed-where-arms-targeted-tpch-validation.json)

The Q70 control and candidate each used the same rank path and returned three rows. The candidate recorded zero native non-NULL rollup activations, and both settings fetched 8,127,440 Arrow IPC bytes. This experiment stayed out of the cumulative build.

The Q11 retry transferred its timing record before running the focused test. Both builds returned the same 2,541 rows and used one native join and two wire batches. Direct equal-scale comparisons reduced Go allocations from 16.976 MB to 13.168 MB. The dedicated comparator tests passed. [Q11 driver PR](https://github.com/redis/redis-adbc-driver/pull/1076)

The Q23 row above compares two reads per setting after 32-second quiet periods on the same loaded fixture. Four consecutive enabled reads separately took 575.888–586.227 ms and returned the same row. PostgreSQL's reference is from the earlier complete run on that fixture. Both Redis native reductions activated, with IPC down from 69.981 MB to 5.226 MB and wire batches down from 179 to 41. Q48's local disjunctions cut wire batches from 54 to 13 and kept the same single result row. [Q23 driver PR](https://github.com/redis/redis-adbc-driver/pull/1062)

Q28 later used one V2 decimal cohort across 11 retained pages. Each of six lanes returned an exact coefficient sum, non-NULL count, and sorted distinct coefficients. The driver merged set members across waves and applied the ordinary AVG conversion. All four validators matched one output row, with all 24 input tables checked. Raw scan IPC fell from 3,075,064 bytes to zero. The cohort had separate module requests, and the raw scan counter went from six batches to zero. Three Go tests and focused Arm64 Rust checks passed. [Targeted validation record](decimal-cohort-ranked-rollup-targeted-tpcds-validation.json), [driver PR](https://github.com/redis/redis-adbc-driver/pull/1085), [module PR](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/79)

Q70 later shared the repeated direct SUM in the rollup output and ranking order, qualifying the native path. It preserved all three rows in the same-fixture comparison, used one native plan, moved from 73 wire batches to two, and fetched zero raw Arrow IPC. All 24 canonical source tables and four validators matched. Five focused Go tests passed, including a synthetic NULL-group case. [Targeted validation record](decimal-cohort-ranked-rollup-targeted-tpcds-validation.json), [Q70 driver PR](https://github.com/redis/redis-adbc-driver/pull/1084)

Q50 reduced two-key matches inside Arrow, then verified the third key before evaluating delay buckets. It kept 187 of 263 candidates, reducing wire batches from 157 to six and Arrow IPC from 9,912,984 bytes to 3,336. The one output row matched four validators, with all 24 source tables checked and three focused Go tests passed. [Targeted validation record](third-key-and-bounded-rank-targeted-tpcds-validation.json), [Q50 driver PR](https://github.com/redis/redis-adbc-driver/pull/1089)

The bounded-rank Q67 experiment kept the native join and its three wire batches fixed. The Redis window retained 1,073 of 27,157 rows, including tied ranks at the cutoff, before the original final ordering and limit. All 100 output rows matched and three focused Go tests passed. Q67 remained about 1.42 ms outside the margin. [Targeted validation record](third-key-and-bounded-rank-targeted-tpcds-validation.json), [Q67 driver PR](https://github.com/redis/redis-adbc-driver/pull/1088)

The Q17 candidate reused 555 joined rows over 18 keys to compute the correlated average. It preserved the exact SQL result, reduced wire batches from three to two, and reduced decoded rows from 573 to 18. Two focused Go tests passed. In a separate Q19 pair, both settings already used capped estimates and complete candidate reads. Pipelining the two advisory samples preserved the same result and work, with a near-zero timing difference. The pipeline stayed out of the cumulative build. [Targeted validation record](joined-average-and-advisory-pipeline-targeted-tpch-validation.json), [Q17 driver PR](https://github.com/redis/redis-adbc-driver/pull/1091)

A separate Q19 pair held pipelined advisory Search enabled and deferred two sequence reads until fallback. Neither enabled sample needed fallback. The pair retained 67 exact Arrow compute rows, 14,288 IPC bytes and two wire batches. All four validators and eight source tables matched, and eight focused Go tests passed. The 0.227 ms median difference left both settings outside the margin. The next full TPC-H candidate keeps sequence deferral disabled. [Targeted validation record](sequence-deferral-targeted-tpch-validation.json)

## PostgreSQL plan observations

The captured plans narrow inputs before expensive work. TPC-H Q4 uses a bitmap index filter and a semi-join. TPC-DS Q23 uses selective index access, hash joins, memoization, and parallel reads. Q78 uses anti-joins, gather merges, and incremental sort. PostgreSQL 18 also brought asynchronous sequential and bitmap reads and improved hash-join and grouping execution. The captured TPC-DS examples used warm shared buffers, so the measurements do not attribute their gaps to asynchronous I/O. [PostgreSQL 18 release notes](https://www.postgresql.org/docs/18/release-18.html)

PostgreSQL 13 introduced incremental sort, which sorts within groups when input already has the leading sort keys. It also let large hash aggregates spill to disk. PostgreSQL 14 added caches for repeated inner-side nested-loop lookups and gave parallel sequential scans larger groups of blocks. PostgreSQL 16 extended incremental sort to more `DISTINCT` plans, enabled presorted input for ordered and distinct aggregates, and added parallel execution for more outer hash joins. These mechanisms address work visible in the measured plans, including repeated lookups, sort work, and joins over large inputs. [Release 13](https://www.postgresql.org/docs/13/release-13.html), [release 14](https://www.postgresql.org/docs/14/release-14.html), [release 16](https://www.postgresql.org/docs/16/release-16.html)

## Five priorities for the driver and module

1. **Check the most selective input first.** A pinned empty-dimension proof eliminated most of Q95's work. Moving Q80's date filter ahead of its returns join similarly reduced the rows that could reach later steps. [PostgreSQL planning examples](https://www.postgresql.org/docs/18/using-explain.html)
2. **Batch correlated work into exact key checks.** Build and reuse key sets for EXISTS, anti-joins, and scalar membership. Q21 used one native witness plan across 180 pages, and Q16 returned one supplier key from its filtered Arrow page.
3. **Return groups and partial aggregates.** Push supported joins and exact reductions into Arrow. Q22 merged SUM and COUNT states before rounding AVG, and Q99 returned six groups after evaluating the ship-delay predicates in the module.
4. **Reuse aggregate work and push shared predicates into derived queries.** Q31 factored a repeated year filter across CTE references. Q75 moved filtering and projections into its branches while retaining one global DISTINCT.
5. **Use compact typed state and share buffers.** Q97 counted the intersection of typed integer keys, and shared Arrow IPC buffers made the wider Q66 projection fit under the existing 256 MiB cap.

Per-query timing summaries and aggregate validation counts accompany this report. The [round-one report](https://github.com/redis/redis-adbc-driver/pull/1028) contains the original benchmark and first set of changes.
