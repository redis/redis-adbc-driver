# Native grouped membership on dedicated EC2

The Arrow module applied Q33’s manufacturer membership filter before building
two of its grouped joins. The third branch used a native star plan. Q33 returned the same 100 rows in all full-suite fetches.

## Q33 feature control

On the same loaded TPC-DS fixture and candidate binaries, eight balanced blocks
alternated native membership off and on. Each block used one warm-up and six
timed full fetches. All 56 fetches returned equal duplicate-preserving row
multisets, and every enabled block median was lower than every disabled one.

| Measure | V18 off | V18 on |
| --- | ---: | ---: |
| Median full fetch | 119.049 ms | 111.879 ms |
| Wire exchanges | 15 | 13 |
| Arrow IPC bytes | 1,377,736 | 1,327,544 |
| Groups returned to the driver by the two grouped plans | 727 | 223 |
| Median client peak RSS across blocks | 150,388 KiB | 149,966 KiB |

The V18 path cut the median by 6.0%. It excluded 2,308 build rows across
the two native grouped plans. The independent full-suite candidate median was
113.897 ms against 36.062 ms for PostgreSQL. The focused Go integration
test passed on the authenticated Redis Software fixture.

## Full-suite results

Each SF 0.1 suite ran on its own task-exclusive Arm64 `m7g.2xlarge` instance.
The control and candidate used the same suite host and loaded both databases
from the same canonical source file for their suite. Original and translated
SQL hashes, table row counts, and
result row counts matched across arms. Redis Software 8.8.0 used verified
4× QPF and the direct shard with Arrow and the fastest profile. PostgreSQL 18.7
used ADBC, JIT off, and up to four parallel workers per gather.

Every query matched the PostgreSQL reference in its warm-up and all three
timed full fetches, preserving duplicate rows. Totals sum the three-sample
median for each query.

| Suite | Queries | Redis control | Redis candidate | PostgreSQL control run | PostgreSQL candidate run |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB | 13 | 0.1706 s | 0.1670 s | 0.2871 s | 0.2883 s |
| TPC-H | 22 | 0.6605 s | 0.6555 s | 1.1273 s | 1.1202 s |
| TPC-DS | 99 | 17.7815 s | 17.6745 s | 35.0264 s | 34.8525 s |

V18 was used only in Q33. The candidate met the per-query margin of
PostgreSQL plus the larger of 20% or 5 ms on 11/13 SSB, 18/22 TPC-H, and
29/99 TPC-DS queries.

The control used [driver fe090659](https://github.com/redis/redis-adbc-driver/commit/fe0906590c45c562bccabbfd0db3f20bb339b14c)
and [module d109dfbe](https://github.com/Redislabs-Solution-Architects/apachearrow-module/commit/d109dfbea6a12ff922a21add87cf27754fa74e1a).
The candidate used [driver 6e56fcc4](https://github.com/redis/redis-adbc-driver/commit/6e56fcc42d198da213d2a025076f37d08aab08ef)
and [module 2883b283](https://github.com/Redislabs-Solution-Architects/apachearrow-module/commit/2883b2830141be0731ffb6ba5db98686504a53d9).

[Per-query timings](timings.csv) · [Suite and Q33 summary](summary.json) ·
[Q33 crossover samples and receipts](tpcds-receipts.json)
