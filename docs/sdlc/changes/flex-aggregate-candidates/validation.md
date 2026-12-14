# Validation

2026-11-29 (UTC). Base: main `4ff23edc`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.**
- **TPC-DS SF1 Q44 on Software Flex** reads 1.83M rows instead of 11.52M. On the same fixture state it ran in 40.3 s, against 90.5 s without the change.
- **Its cold harness warm-up still times out,** with or without the change: after the harness setup, cold rows came at about 6,000 a second on this fixture.
- **All 99 TPC-DS queries** validate at SF 0.1. No SF 0.1 plan changed.

## Unit and integration tests

- **`TestTupleHavingExprAdmits`** (no Redis):
  - Admitted: aggregates, constants, comparisons, logic, arithmetic and uncorrelated scalar subqueries, including Q44's `HAVING`.
  - Refused: correlated subqueries, `EXISTS`, columns, functions and other aggregates.
- **`TestSQLFlexPartitionedAggregateCandidates`** (Flex mode on Redis Software RAM, 131,572 rows):
  - A Q44-shaped aggregate with a `HAVING` subquery returns the rows of the same query on an identical RAM table. It reads the filter's candidates (`complete_flex_candidates`), under half the table's rows.
  - With a shared budget too small for them, it reads every row of the directory and returns the same rows.
  - A `HAVING` subquery returning more than one row fails only where a group exists, as on RAM.
- **Failures recorded first:**
  - Before the change, the integration test failed: the plan had no `complete_flex_candidates`, and the derived table's aggregate ran serially.
  - With the first version of the change, it found two defects, fixed before validation:
    - **A deadlock:** the outer aggregate held its whole worker grant through the merge, and its `HAVING` subquery waited for workers until the 900 s statement timeout.
    - **Repeated work:** the 16 merge shards each evaluated the subquery, sharing the statement's cache (350,864 rows read, 16 × 21,929).
  - The fixed version passed the test under the race detector.
- **Aggregate, Flex, partition and `HAVING` integration tests** (`-run 'Aggregate|Flex|Partition|Having|Grouping|Distinct|GroupBy'`) pass, run through `software-setup.sh --exec` on a Software RAM fixture with verified 4x QPF.
- **Unit-only suite:** `cd go && env -u REDIS_URI -u REDIS_FLEX_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...` passes.

## Deployment

The TPC-DS fixture of [#729](https://github.com/redis/redis-adbc-driver/pull/729) through [#737](https://github.com/redis/redis-adbc-driver/pull/737):
- Redis 8.8.0 Flex, 1 shard, 8 GiB RAM tier of 64 GiB, verified active 4x QPF, TLS, AOF every second, Search disk settings 8/2/3 MiB.
- TPC-DS SF1 in schema `tpcds` and SF 0.1 in `tpcds01`, managed tables.
- A 4-CPU / 8 GiB Linux client in the server's network namespace.
- Another session's Redis container shared the Docker host.

Libraries, built from one tree: main's driver code (`4ff23edc`), without and with this change:
- without: `63741c82…`;
- with: `cd0ff7eb…`.

## TPC-DS SF 0.1 on Flex

`run.py tpcds --reuse-loaded` with this change: **99 of 99 validated**.
- **No plan changed:** rows read in every warm-up are the same as without the change. At SF 0.1, Q44's `ss_store_sk = 4` matches no row.
- **Times:** Q1, Q14, Q23 and Q38 were slower, with identical rows read. The same queries varied that way between earlier runs on this fixture.

## TPC-DS SF1 Q44 on Flex

**Profiles,** single runs in fresh clients with a 180 s deadline, using a local build that records each stage:

| Library | Time | Rows read | Redis commands |
|---|---:|---:|---:|
| without | 90.46 s | 11,521,636 | 11,566,941 |
| with | 40.30 s | 1,833,108 | 1,845,145 |
| with, earlier run | 35.94 s | 1,833,088 | 1,845,092 |

With the change, each of the four aggregates reads `store_sales`' 458,272 candidates of `ss_store_sk = 4`, in 112 chunks. Without it, each reads all 2,880,404 rows. One of them, the derived table with its `HAVING`, ran serially.

**Harness focused runs** (each label with its own setup: count check and compaction gate):

| Run | Q44 |
|---|---|
| without, 1 | timeout in the warm-up: 134,400 rows read by the deadline |
| with, 1 | timeout in the warm-up: 348,416 rows read by the deadline |

- **The setup is slow on this fixture:** it counts every table's rows (32 minutes for these runs) and leaves the next query cold.
- **The second round was stopped,** which would have timed out the same way.

## Not covered

- **The cold harness warm-up:** it still times out on this fixture.
- **Duplicate derived tables:** Q44's two identical ones are evaluated separately; sharing them would halve its reads.
- **The PostgreSQL differential corpus** was not run locally; see the PR's CI.
- **Review:** human review is pending.
