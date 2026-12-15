# Composite-key intermediates on dedicated EC2

TPC-DS Q23’s frequent-item CTE counts item/date pairs and applies a
`HAVING` filter. The native Arrow path merges exact typed pairs across the
pinned probe pages and returns potential survivors. The driver applies the
exact description multiplicities and final `HAVING` predicate. The catalog
and web branches reuse the resulting statement-local CTE.

## Q23 work removed

| Full-suite Q23 measure | Redis control | Redis candidate |
| --- | ---: | ---: |
| Median full fetch | 535.864 ms | 476.226 ms |
| Item/date pairs reaching Go | 149,377 | 6 |
| Wire exchanges | 39 | 35 |
| Whole-query Arrow IPC bytes | 5,237,216 | 5,238,184 |

The native command merged 149,377 exact groups in one invocation per fetch
and returned six pairs. The final one-row result matched PostgreSQL in the
warm-up and all three timed fetches. PostgreSQL took 341.915 ms in the
candidate suite run.

## Q23 feature control

Eight balanced blocks alternated the feature on and off on the same loaded
fixture and candidate binaries. Each block used one warm-up and six timed
full fetches. All 56 results matched, and every enabled block median was
lower than every disabled one.

| Measure | Feature off | Feature on |
| --- | ---: | ---: |
| Median full fetch | 528.177 ms | 473.260 ms |
| Median client peak RSS across blocks | 211,902 KiB | 188,410 KiB |
| Wire exchanges | 39 | 35 |

The feature lowered Q23 latency by 10.4%. The authenticated Go integration
test passed on the EC2 Redis Software fixture.

## Full-suite results

Every query matched PostgreSQL in the warm-up and all three timed fetches.

| Suite | Queries | Redis control | Redis candidate | PostgreSQL control run | PostgreSQL candidate run |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB | 13 | 0.1600 s | 0.1584 s | 0.2819 s | 0.2836 s |
| TPC-H | 22 | 0.6864 s | 0.6965 s | 1.1656 s | 1.1800 s |
| TPC-DS | 99 | 18.3534 s | 18.2086 s | 35.0051 s | 35.0368 s |

The native command ran only for Q23. The candidate met the per-query
margin of PostgreSQL plus the larger of 20% or 5 ms on 11/13 SSB, 19/22
TPC-H, and 29/99 TPC-DS queries.

## Method

Each SF 0.1 suite ran on its own task-exclusive Arm64 `m7g.2xlarge` instance.
The control and candidate used the same suite host and loaded both databases
from the same canonical source file. Original and translated SQL hashes,
loaded table row counts, and result row counts matched across the two runs.
Redis Software 8.8.0 ran on the direct shard with verified 4× QPF, Arrow,
and the fastest profile. PostgreSQL 18.7 used ADBC, JIT off, and up to four
parallel workers per gather.

The test validates the complete results as duplicate-preserving multisets.
Suite totals sum the per-query median of three timed full Arrow fetches
after one warm-up. SSB used 13 queries, TPC-H 22, and TPC-DS 99.

The control used [driver fe090659](https://github.com/redis/redis-adbc-driver/commit/fe0906590c45c562bccabbfd0db3f20bb339b14c)
and [module d109dfbe](https://github.com/Redislabs-Solution-Architects/apachearrow-module/commit/d109dfbea6a12ff922a21add87cf27754fa74e1a).
The candidate used [driver 98b71e2a](https://github.com/redis/redis-adbc-driver/commit/98b71e2a7a7c08ddc36d24753e520ae5a15b9bc8)
and [module 417bd6c](https://github.com/Redislabs-Solution-Architects/apachearrow-module/commit/417bd6ca7aac9fe82cd67856f90509d9e2e4ea1e).

[Per-query timings](timings.csv) · [Suite and Q23 summary](summary.json) ·
[Q23 crossover samples and receipts](tpcds-receipts.json)
