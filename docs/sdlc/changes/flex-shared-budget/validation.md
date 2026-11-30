# Validation

2026-11-30 (UTC). Base: main `60a66a0e`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.**
- **TPC-DS SF1 Q78 on Software Flex** reads 1.49M rows instead of 3.81M. In profiles it took 26.6 s instead of 53.6 s, because `ss`'s year 2000 now reads its candidates (2,164 chunks of 256 rows) instead of `store_sales`' directory.
- **No other plan changed** among the 13 failing TPC-DS SF1 queries profiled.
- **All 99 TPC-DS queries** validate at SF 0.1, where no table is large enough for the budget to change.

- **In harness focused runs,** Q78's cold warm-up still times out with or without the change. Q75 validated in 54.9 s median, a first at SF1 on this fixture, from the earlier changes: its plan is the same without this one.

## Unit and integration tests

- **`TestFlexSharedFor`** (no Redis), budgets:
  - unknown size, SF 0.1 `store_sales` and a table of exactly twice the default: 524,288;
  - SF1 `catalog_sales`: 720,774;
  - SF1 `store_sales` and `inventory`: 1,000,000.
  - Key bytes are in proportion.
  - Q78's 576,000 candidates under a 66-character snapshot prefix are admitted, and refused by the default budget; 1,000,001 are refused.
  - Tests that shrink both budgets keep theirs.
- **Updated tests:** `TestSQLFlexPartitionedAggregateCandidates` and the parallel Flex join test also shrink `flexSharedCandidatesMax`, so their small budgets still force the directory path.
- **Unit-only suite:** `cd go && env -u REDIS_URI -u REDIS_FLEX_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...` passes.
- **Integration:** the Flex, star, snowflake, aggregate, partition, candidate and join tests (`-run 'Flex|Star|Snowflake|Aggregate|Partition|Candidate|Join'`) pass. They ran through `software-setup.sh --exec` on a Software RAM fixture with verified 4x QPF.

## Deployment

The TPC-DS fixture of [#729](https://github.com/redis/redis-adbc-driver/pull/729) through [#741](https://github.com/redis/redis-adbc-driver/pull/741):
- Redis 8.8.0 Flex, 1 shard, 8 GiB RAM tier of 64 GiB, verified active 4x QPF before and after the runs, TLS, AOF every second.
- `search-max-search-results` 1,000,000.
- TPC-DS SF1 in `tpcds` and SF 0.1 in `tpcds01`, managed tables.
- A 4-CPU / 8 GiB Linux client in the server's network namespace.

Libraries, built from main `60a66a0e` without and with this change: `69c66b54…` and `02ae85c3…`.

## TPC-DS SF 0.1 on Flex

`run.py tpcds --reuse-loaded` with this change: **99 of 99 validated**. Rows read are the same as in the previous run on main's code in every query.

## TPC-DS SF1 on Flex: profiles

Single runs in fresh clients with a 180 s deadline, using builds that record each stage. For each query the two libraries ran back to back, alternating which ran first; the second run finds a warmer cache. Each cell is time and rows read.

| Query | without | with |
|---|---|---|
| Q78 | 53.6 s, 3,814,563 | **26.6 s, 1,488,020** |
| Q4 | timeout, 3,819,910 | timeout, 4,804,914 |
| Q14 | timeout, 4,191,524 | OOM-killed |
| Q23 | OOM-killed | OOM-killed |
| Q2 | 36.9 s, 2,234,711 | 22.2 s, 2,234,711 |
| Q64 | 39.2 s, 6,076,793 | 174.2 s, 6,076,793 |
| Q75 | 41.4 s, 1,221,589 | 29.1 s, 1,221,589 |
| Q35 | 19.2 s, 2,616,512 | 23.5 s, 2,616,512 |
| Q22 | timeout, 2,825,406 | timeout, 5,245,374 |
| Q72 | OOM-killed | OOM-killed |
| Q18 | 14.6 s, 236,859 | 7.0 s, 236,859 |
| Q44 | 25.9 s, 1,833,108 | 54.4 s, 1,833,108 |
| Q95 | 69.2 s, 1,512,340 | 31.7 s, 1,512,340 |

- **Q78:** its first stage, `ss`, read 2,164 candidate chunks instead of 11,252 directory chunks. Its `ws` and `cs` stages read candidates in both.
- **Unchanged plans:** for every query that completed in both runs, rows read and Redis commands are identical, and the time differences follow the run order. Q4 and Q22 read the same directory stages in both, and differ only in how far they got by the deadline.
- **Q14 was checked further:**
  - Without the change, rerun warm, it timed out (183.9 s, 3.0M rows, 3.5 GB of heap).
  - With it, a 90 s run and a 175 s run read the same stages as without. The 175 s run reached a further `web_sales` stage, which reads candidates in both builds (432k of 720k rows), and timed out with client memory rising steadily to 6.9 GiB.
  - Its OOM in the A/B came from getting further in that run, not from this change.

## TPC-DS SF1 on Flex: harness focused runs

Each label ran its own setup (count check and compaction gate, 21–22 minutes), then each query in a fresh client: a warm-up, then three timed runs.

| Label | Query | Result |
|---|---|---|
| with | Q78 | timeout in the warm-up, 370,312 rows read |
| with | Q95 | timeout in the warm-up, 576,512 rows read |
| with | Q18 | timeout in the warm-up, 217,501 rows read |
| with | Q44 | timeout in the warm-up, 458,272 rows read |
| with | Q2 | timeout in the warm-up, 396,633 rows read |
| with | Q75 | **validated:** 54.91 s median (warm-up 56.83 s; 54.91 / 55.45 / 51.66 s), 1,221,589 rows read |
| with | Q35 | timeout in the warm-up, 1,072,624 rows read |
| with | Q64 | timeout in the warm-up, 857,539 rows read |
| without | Q78 | timeout in the warm-up, 517,000 rows read |

After the setup, each query's warm-up reads cold: up to about 18,000 rows a second here. A query that completed in the profiles on a warmer cache times out in it.

## Not covered

- **Other TPC-DS SF1 queries,** which already completed, were not profiled again. Their plans change only where a filter keeps between 524,288 rows and half of a table of over 1,048,576 rows.
- **Search's result limit:** a site with a lower `search-max-search-results` falls back as before, but this was not tested.
- **The PostgreSQL differential corpus** was not run locally; see the PR's CI.
- **Review:** human review is pending.
