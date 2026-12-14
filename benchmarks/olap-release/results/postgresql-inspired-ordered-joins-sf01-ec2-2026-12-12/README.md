# Ordered windows and bounded join reductions on dedicated EC2

Each selected SF 0.1 suite ran on a dedicated Arm64 EC2 m7g.2xlarge instance.
The primary comparison held the source data, query selection, projection, and
benchmark harness fixed. Redis Software ran with
TLS, RESP3, and verified active 4× QPF. DuckDB validated one warm-up and three
timed full fetches for each query and phase. PostgreSQL ran as a baseline
reference under the same profile. The TPC-DS load was restarted after fixing
a duplicate projection field. Both measured phases used that corrected projection.

| Component | Baseline | Candidate |
| --- | --- | --- |
| Redis ADBC driver | `10fd7b84` | `f7daa298` |
| Redis Arrow module | `c2dd2ce7` | `b0227861` |

The driver reuses full window ordering or sorts only within bands that
share the leading key. The module combines duplicate terminal matches into
one checked reduction with a multiplicity when the last build uses only
its join key. Separate controls exercise those two paths. The weighted path
requires direct aggregate inputs, so the arithmetic expression in TPC-H Q9
and the CASE expression in TPC-DS Q72 are outside its scope.

The correlated witness experiment evaluates an additional driver change on
the covering witness implementation in [driver PR #972](https://github.com/redis/redis-adbc-driver/pull/972)
and [module PR #33](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/33).
It is independent of the primary suite comparison.

[Weighted module PR #34](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/34) ·
[Ordered window PR #973](https://github.com/redis/redis-adbc-driver/pull/973) ·
[Witness pruning PR #974](https://github.com/redis/redis-adbc-driver/pull/974)

## Matched query timings

Suite totals sum individual query medians. PostgreSQL is the baseline-phase
reference. The primary TPC-H Q21 measurement excludes witness pruning.

| Suite | Validated pairs | Redis baseline (ms) | Redis candidate (ms) | Change | PostgreSQL (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB | 2 | 48.05 | 46.32 | -3.6% | 65.03 |
| TPC-H | 4 | 1745.85 | 1739.89 | -0.3% | 366.79 |
| TPC-DS | 3 | 4163.07 | 4190.83 | +0.7% | 314.04 |

| Query | Redis baseline (ms) | Redis candidate (ms) | PostgreSQL (ms) | Rows |
| --- | ---: | ---: | ---: | ---: |
| SSB 2.1 | 24.20 | 23.54 | 30.18 | 280 |
| SSB 4.1 | 23.85 | 22.77 | 34.85 | 35 |
| TPC-H Q1 | 59.18 | 59.43 | 131.35 | 4 |
| TPC-H Q9 | 81.64 | 77.41 | 156.68 | 175 |
| TPC-H Q21 | 1363.85 | 1363.25 | 68.72 | 47 |
| TPC-H Q22 | 241.18 | 239.80 | 10.04 | 7 |
| TPC-DS Q42 | 8.90 | 9.04 | 18.93 | 4 |
| TPC-DS Q51 | 2206.88 | 2223.84 | 162.28 | 100 |
| TPC-DS Q72 | 1947.29 | 1957.95 | 132.83 | 49 |

Overall the sum of medians moved from 5.957 s to 5.977 s (+0.34%)
across all nine queries. This run shows no aggregate speedup for the selected
SQL workload.

## Isolated execution controls

| Control | Baseline or gate off (ms) | Candidate or gate on (ms) | Work recorded |
| --- | ---: | ---: | --- |
| Repeated terminal build keys | 23.783 | 1.510 | 0 → 3,968 repeated build rows collapsed |
| Unique terminal build keys | 1.477 | 1.515 | 0 → 0 repeated build rows collapsed |
| Presorted window prefix | 148.140 | 137.405 | 0 → 1 partitions reused |
| Unsorted window prefix | 158.731 | 162.104 | 0 → 0 partitions reused |
| Sparse correlated witness lookup | 21.539 | 20.545 | 10 → 2 pages read and 3,216 → 1,600 request key bytes |

The weighted probe compared the pinned module builds on the TPC-H host.
Its repeated-key input has 4,096 build rows, 128 distinct build keys,
and 8,192 probe rows. The join produces 262,144 logical rows. The module
returned identical aggregate states in all 30 trials per revision and
shape. The same-binary window and witness controls used eight timed
samples per gate setting and matched result digests throughout.

The window control sorts 32,768 generated rows by two integer expressions.
TPC-DS Q51 returned the same 100-row multiset in a separate on/off check
and recorded zero reused partitions in both cases. The TPC-H Q21 witness
check returned the same 47-row multiset. It read 89 pages in each mode
and sent 778,080 versus 775,328 key bytes. That canonical check is one
execution per setting. The sparse control is the repeated timing test.
The witness timings used driver `264595ff` and module `580441ce`.
After timing, PR #974 incorporated the parent branch’s pipeline byte
cap and the test fixture guard. The timed revision remains in its history.

[Machine-readable samples, validation and execution receipts](results.json)

## Focused correctness tests

The driver compared ordered, partially ordered, and fallback cases against
the original sort, including tie boundaries and NULL order. A local Redis
Software integration test verified an independent SQL checksum and the
window reuse receipt with its gate disabled and enabled. The module's
Linux Arm64 release build, 35 Rust tests, and Go ingest tests passed.
The witness draft passed focused driver tests with the covering module on
Redis Software. The existing disjoint-join SQL test now requests the
Arrow fixture explicitly and passed on that fixture.

## EC2 teardown

AWS confirmed termination of all three instances and no surviving network
interfaces for this run. The root volumes were unattached with deletion
in progress on the final recheck at 5:31 p.m. Pacific on Dec 12.

## References

- [PostgreSQL 19 release notes](https://www.postgresql.org/docs/19/release-19.html)
- [PostgreSQL EXPLAIN documentation on incremental sort](https://www.postgresql.org/docs/19/using-explain.html)
- [Ordered window verification plan](../../../../docs/sdlc/changes/arrow-ordered-window-input/plan.md)
