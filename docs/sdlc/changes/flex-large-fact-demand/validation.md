# Validation

2026-11-29 (UTC). Base: main `5959fb17`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.**
- **SF1 Q85 on Software Flex** validates in 35.2 s median; without the change it times out twice.
- **SF1 Q18** reads 237k rows instead of 2.42M, but its cold warm-up still times out: it reads 137,200 filtered `customer_demographics` rows from flash before any fact row. Warm, it took 13.6 s against 29.4 s.
- **All 99 TPC-DS queries** validate at SF 0.1. In a same-fixture A/B, Q85 is 1.5× faster and the other queries checked are unchanged.

## Unit tests (no Redis)

- **`TestFlexLargeFactDemandLimit`:**
  - Q18's `cd2` by customer: 16,384.
  - `catalog_sales` by item: the shared budget over a fan-out of 81.
  - A fan-out the budget cannot carry, a small fact, and missing row counts: 4,096.
- **`TestFlexLargeFactDemandUnion`:**
  - A 7,062-key demand is built and pushed as 7,062 Search terms with Flex.
  - It is not built for an unfiltered dimension or without a large fact's limit.
  - It is not pushed by a correlated subquery's executor or on RAM.
- **`TestSnowflakeLargeTableJoinsSmallTableBranch`:** in a Q85-shaped join, the second large reference joins the small table's branch, and the status equality is a residual.
- **`TestSnowflakeLargeTableBranchMatchesEagerJoin`:** that streamed join returns exactly the eager join's rows.
- **Failures recorded first:**
  - With the dimension's limit ignored in `starFactDimensionDemand` and `unionTerm`, `TestFlexLargeFactDemandUnion` failed: "large fact demand not built".
  - Without the tree rule, the branch test failed: branches `map[cd2.:[cd2.] wr.:[wr.]]`, want `map[wr.:[wr. cd2.]]`. The equality test passed either way.
- **Unit-only suite:** `cd go && env -u REDIS_URI -u REDIS_FLEX_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...` passes; exit 0.

## Deployment

The TPC-DS fixture of [#729](https://github.com/redis/redis-adbc-driver/pull/729) through [#733](https://github.com/redis/redis-adbc-driver/pull/733):
- Redis 8.8.0 Flex, 1 shard, 8 GiB RAM tier of 64 GiB, verified active 4x QPF before and after every run, TLS, AOF every second, Search disk settings 8/2/3 MiB.
- TPC-DS SF1 in schema `tpcds` and SF 0.1 in `tpcds01`, managed tables, gated for compaction.
- A 4-CPU / 8 GiB Linux client in the server's network namespace.
- Another session's Redis container shared the Docker host.

Libraries, built from one tree: main with [#735](https://github.com/redis/redis-adbc-driver/pull/735) (`5afe6e8a`), without and with this change:
- without: `42db190c…`;
- with: `63741c82…`.

## TPC-DS SF 0.1 on Flex

`run.py tpcds --reuse-loaded` with this change: **99 of 99 validated**.

Rows read in each query's warm-up, against an earlier run on the same fixture:
- Plans changed for Q85 (196,420 rows read, now 4,353) and Q64 (824,555, now 752,237).
- Q31 and Q39 changed from [#732](https://github.com/redis/redis-adbc-driver/pull/732)'s CTE pushdown, which the earlier run's library lacked.
- Q1 and Q2 were slower, with identical rows read and Redis commands.

**Same-fixture A/B,** harness focused runs alternating the libraries:

| Query | without | with | without | with |
|---|---:|---:|---:|---:|
| Q1 | 0.26 s | 0.27 s | 0.27 s | 0.26 s |
| Q2 | 2.26 s | 2.13 s | 2.09 s | 2.06 s |
| Q64 | 2.98 s | 3.00 s | 2.90 s | 2.86 s |
| Q85 | 2.39 s | **1.54 s** | 2.27 s | **1.53 s** |

The suite's Q1 and Q2 times were noise.

## TPC-DS SF1 on Flex

**Profiles,** one run each in fresh clients with a 180 s deadline and a local build that records every stage's diagnostics, on the libraries' trees:

| Query | Stage | Without | With |
|---|---|---|---|
| Q18 | rows read / Redis commands | 2,417,084 / 2,438,919 | 236,859 / 240,127 |
| Q18 | `cd2` stage | all 1,920,800 rows | 7,062 candidates, by a 7,062-term demand |
| Q18 | time, first run of the session / warm | 154.5 s / 29.4 s | 27.6 s / 13.6 s |
| Q85 | rows read | 2,141,566 | 163,426 |
| Q85 | `cd2` | a dimension of all 1,920,800 rows (87 s) | 151 rows, by key demand from its branch |
| Q85 | time | 103.0 s | 14.2 s |

**Harness focused runs,** alternating the libraries, each label with its own setup (count check and compaction gate):

| Run | Q18 | Q85 |
|---|---|---|
| without, 1 | timeout in the warm-up, 121,856 rows read | timeout in the warm-up, 393,310 rows read |
| with, 1 | not run: the setup's count check got no reply within the 5-minute read timeout | not run |
| without, 2 | timeout in the warm-up, 56,832 rows read | timeout in the warm-up, 393,054 rows read |
| with, 2 | timeout in the warm-up, 44,032 rows read | **validated**: 35.2 s median (warm-up 47.7 s; 43.05 / 35.20 / 33.24 s), 163,456 rows read |

**The fixture was degraded during these runs:**
- The Flex container was at its 20 GiB limit, with 20.2 GB of anonymous memory and 185 MB of page cache.
- Search index memory was 17.8 GB across the 48 indexes of both schemas.
- The setups' count checks took 23–29 minutes.
- Redis used about 150% CPU at 4 operations per second, and settled within about an hour.

Earlier the same day, the profiles above ran on the same fixture, so cold times here are slower than those.
## Not covered

- **Q18's cold warm-up:** it still reads 137,200 filtered rows of `cd1` before the fact, where the fact's 19k candidate rows need far fewer of them.
- **Q35 and Q64:** their key demand is above the new limit (100,000 and 93,875 keys), so each still reads `customer_demographics` whole. Q35's faster profile in this session came from a warmer cache, not this change.
- **The integration suite and the PostgreSQL differential corpus** were not run locally; see the PR's CI.
- **Review:** human review is pending.
