# Validation

2026-11-29 (UTC). Base: main `88a59736`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.**
- **TPC-DS SF1 Q95 on Software Flex** now completes: 136.8 s, with 2.47 GB of heap. Without the change its client was OOM-killed at the 8 GiB limit. It is still over the 60 s statement deadline: its self-join reads `web_sales` twice from flash.
- **All 99 TPC-DS queries** validate at SF 0.1. In a same-fixture A/B, the queries checked are unchanged.

## Unit and integration tests

- **`TestSetOnlyCTEs`** (no Redis), fifteen statements:
  - Set-only: Q95's two `IN` bodies; `EXISTS` and `NOT IN`; `= ANY` with `ORDER BY`; a join in the body.
  - Not set-only: a reference in the main FROM, or in a `UNION ALL` branch; a scalar subquery; a body with an aggregate, `GROUP BY`/`HAVING`, `LIMIT`, a window function, a derived table or a set operation; no reference; a reference shadowed by an inner WITH.
- **`TestSQLSetOnlyCTEMaterializesDistinctRows`,** in RAM and Flex modes on Redis Software RAM:
  - A Q95-shaped query over 300 orders returns the result computed in Go.
  - The set path runs once and drops duplicate rows.
  - A WITH query that a reference reads as a bag keeps every row: its `COUNT(*)` equals the self-join's.
- **Failure recorded first:** with the first version, the integration test failed ("0 runs"): a join's plan is an in-memory join relation, which `streamable` refuses. `distinctSetRows` now admits a join relation.
- **Integration:** the CTE, subquery, semi-join, IN list, `EXISTS`, `UNION` and `DISTINCT` tests (`-run 'CTE|Cte|With|Recursive|Subquer|Semi|InList|Exists|SetOnly|Union|Distinct'`) pass. They ran through `software-setup.sh --exec` on a Software RAM fixture with verified 4x QPF.
- **Unit-only suite:** `cd go && env -u REDIS_URI -u REDIS_FLEX_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...` passes.

## Deployment

The TPC-DS fixture of [#729](https://github.com/redis/redis-adbc-driver/pull/729) through [#737](https://github.com/redis/redis-adbc-driver/pull/737):
- Redis 8.8.0 Flex, 1 shard, 8 GiB RAM tier of 64 GiB, verified active 4x QPF, TLS, AOF every second.
- TPC-DS SF1 in `tpcds` and SF 0.1 in `tpcds01`, managed tables.
- A 4-CPU / 8 GiB Linux client in the server's network namespace.

Libraries, of main's driver code (`4ff23edc`), without and with this change: `63741c82…` and `77405a58…`.

## TPC-DS SF 0.1 on Flex

`run.py tpcds --reuse-loaded` with this change: **99 of 99 validated**.
- **Plans:** rows read are unchanged in every query.
- **Times:** fifteen queries were slower than in an earlier run, with identical rows read.

**Same-fixture A/B,** harness focused runs alternating the libraries, for those queries and Q95:

| Query | without | with | without | with |
|---|---:|---:|---:|---:|
| Q1 | 0.24 s | 0.26 s | 0.24 s | 0.25 s |
| Q2 | 2.03 s | 2.01 s | 2.05 s | 2.05 s |
| Q4 | 3.41 s | 3.46 s | 3.54 s | 3.50 s |
| Q23 | 5.15 s | 5.07 s | 4.98 s | 4.80 s |
| Q95 | 0.56 s | 0.56 s | 0.57 s | 0.57 s |

The suite's slower times were noise on this fixture.

## TPC-DS SF1 Q95 on Flex

Profiles: single runs in fresh clients with a 180 s deadline and a local build that records each stage.
- **Without the change,** the client was OOM-killed: `Killed`, at its 8 GiB limit. In the SF1 suite run on main `7c83c486` it was OOM-killed 55.7 s into the warm-up.
- **With the change:** 136.81 s, 1 row, 1,512,340 rows read, 2.47 GB of heap.
  - Building `ws_wh` reads `web_sales` twice: 719,384 rows as the self-join's dimension (85 s), then 719,384 as its fact (42 s).
  - The set materialization keeps one row per order and pair of warehouses.
  - The rest of the query took about 9 s.

## Not covered

- **The 60 s deadline:** Q95 at SF1 still exceeds it on this fixture. The self-join reads its table twice, and the cold read rate is low.
- **Unread columns:** they still make rows distinct; see the spec.
- **The PostgreSQL differential corpus** was not run locally; see the PR's CI.
- **Review:** human review is pending.
