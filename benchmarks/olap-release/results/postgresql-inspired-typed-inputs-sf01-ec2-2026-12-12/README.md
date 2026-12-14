# Typed residuals and direct reductions on dedicated EC2

The paired comparison uses a separate arm64 EC2 instance for each selected
suite at scale factor 0.1. The baseline and candidate for each suite use the
same instance, source data, query manifest, and harness. Redis Software uses
the direct Arrow backend with TLS, RESP3, and verified active 4× QPF.

| Component | Baseline | Candidate |
| --- | --- | --- |
| Redis ADBC driver | `adaf2d66` | `6d81c650` |
| Redis Arrow module | `08cf03a5` | `6612d8ea` |

The driver keeps supported text-prefix and exact numeric residuals on
positional aggregate inputs. The module reads direct reduction fields from
typed row cells and keeps compound expressions in its existing evaluator.
The focused controls measure the two changes separately from the selected
end-to-end query comparisons.

PostgreSQL 18 added skip scans and reduced hash join and GROUP BY overhead.
PostgreSQL 19 added eligible pre-join aggregation and more anti-join
rewrites. TPC-H Q22 still took about 371 ms after projected membership
bitmaps in the prior Redis experiment. PostgreSQL's captured plan used
index-only probes of the orders customer-key index.
[PostgreSQL 18](https://www.postgresql.org/docs/18/release-18.html) ·
[PostgreSQL 19](https://www.postgresql.org/docs/19/release-19.html) ·
[Prior Q22 evidence](../postgresql-keyset-joins-sf01-ec2-2026-12-12/README.md)

## Selected SQL queries

All nine query pairs validated against DuckDB, including one warm-up and
three timed full fetches in each phase. The table sums the timed median for
each selected query.

| Suite | Validated pairs | Baseline | Candidate | Change |
| --- | ---: | ---: | ---: | ---: |
| SSB | 2/2 | 48.286 ms | 47.755 ms | −1.10% |
| TPC-H | 4/4 | 492.495 ms | 356.465 ms | −27.62% |
| TPC-DS | 3/3 | 1,978.296 ms | 1,938.905 ms | −1.99% |

Canonical TPC-H Q22 went from 371.754 to 242.974 ms in the combined
comparison. The same-binary control below isolates the driver's effect.

[Query-level timings, receipts, and control samples](results.json)

## Module control

The TPC-H host timed 30 requests per build and shape across four pages of
8,192 rows. Each measured request used two workers, and both builds returned
identical exact Arrow IPC digests.

| Direct reduction | Baseline | Candidate | Change |
| --- | ---: | ---: | ---: |
| Dense scalar | 3.2465 ms | 2.0023 ms | −38.3% |
| Dense grouped | 4.6502 ms | 3.4492 ms | −25.8% |
| 1% selective scalar | 0.7002 ms | 0.6586 ms | −5.9% |
| 1% selective grouped | 0.7966 ms | 0.7415 ms | −6.9% |

Compound-expression medians improved 4.5% for scalar and 5.5% for grouped
reductions. Those expressions continue to use the existing evaluator.

## Driver control

The TPC-H host also compared the two residual settings on the same
candidate driver binary and fixture. Eight warm paired runs per query
returned identical validated result digests. Every enabled sample recorded
one typed aggregate residual and every disabled sample recorded zero.

| Query | Residual disabled | Residual enabled | Change |
| --- | ---: | ---: | ---: |
| Full TPC-H Q22 | 380.258 ms | 245.573 ms | −35.4% |
| Q22 scalar AVG subquery | 240.378 ms | 107.832 ms | −55.1% |

## Cleanup

AWS confirmed all three instances terminated and zero benchmark network
interfaces remained. At 5:02 p.m. PT the three unattached root volumes
were in the AWS deleting state.

[Driver PR #970](https://github.com/redis/redis-adbc-driver/pull/970) · [Module PR #32](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/32)
