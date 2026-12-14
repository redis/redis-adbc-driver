# Validation

2026-11-30 (UTC). Base: main `66d37419`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.**
- **TPC-DS SF1 Q23 on Software Flex** now completes: 177.1 s, 4 rows. Client memory peaked at about 2.6 GiB, where the client used to be OOM-killed at its 8 GiB limit.
- **Its time is all reads:** `store_sales` read from flash three times, so it is still over the 60 s deadline.
- **All 99 TPC-DS queries** validate at SF 0.1, where Q23's `best_ss_customer` streams through the new cross dimension. Rows read are unchanged in every query.

## Unit and integration tests

- **`TestSnowflakeSmallCrossRelation`** (no Redis), on the in-memory snowflake fixture. Each case compares the streamed rows with the eager join's:
  - Q23's shape: a fact, a joined table and a one-row relation read only by `HAVING`;
  - a two-row relation, which doubles the joined rows;
  - a relation its filter empties;
  - a 65-row relation, which keeps the eager join.
- **Failure recorded first:** without the change, the three cross cases kept the eager join (`lookup_join_order`).
- **Rejection cases:** the first version also admitted two of `TestSnowflakeRejectsUnsafeShapes`' and `TestSnowflakeOuterLeafRejectsUnsafeShapes`' cases. In each, an inner join's ON over a NULL-supplying table had left the relation without an edge.
  - The rule now refuses cross dimensions with outer items, and when a cross condition reads them. Those cases are rejected again.
  - The plain cross-product case now joins the 275-row `partsupp`.
- **Unit-only suite:** `cd go && env -u REDIS_URI -u REDIS_FLEX_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...` passes.
- **Integration:** the snowflake, star, join, cross, outer, Flex, CTE and aggregate tests pass, through `software-setup.sh --exec` on a Software RAM fixture with verified 4x QPF.

## Deployment

The TPC-DS fixture of [#729](https://github.com/redis/redis-adbc-driver/pull/729) through [#742](https://github.com/redis/redis-adbc-driver/pull/742):
- Redis 8.8.0 Flex, 1 shard, 8 GiB RAM tier of 64 GiB, verified 4x QPF, TLS.
- TPC-DS SF1 in `tpcds` and SF 0.1 in `tpcds01`, managed tables.
- A 4-CPU / 8 GiB Linux client in the server's network namespace.

The library of this change is `e6570dc3…`. The SF1 runs used builds of the same tree that also record each stage and write a Go heap profile every 10 s.

## TPC-DS SF 0.1 on Flex

`run.py tpcds --reuse-loaded`: **99 of 99 validated**.
- **Rows read** are the same in every query as in the previous run on main's code.
- **Q23** took 4.37 s median. Its `store_sales` has 288k rows, above `snowflakeMinFactRows`, so `best_ss_customer` streams with `max_store_sales` as a cross dimension.

## TPC-DS SF1 Q23 on Flex

**Without the change** (main `66d37419`, 240 s deadline): OOM-killed. Its last heap profile had 3.11 GB in use:
- 82% `decodeRowCapacity`, under `runJoin`, `scanMem` and `serialDriverAggregate`, in `materializeCTE`: `best_ss_customer`'s eager join, holding every joined row.
- 16% `runJoin` itself.

**With the change,** 240 s deadline, where it timed out:
- **Memory:** in-use heap stayed between 106 MB and 285 MB.
- **Plan:** `best_ss_customer`'s join streamed, its dimensions holding 100,000 customers and the single `max_store_sales` row.

**With the change,** 600 s deadline: **completed in 177.11 s, 4 rows**, 9,062,250 rows read.
- **Memory:** client memory, sampled every 30 s, rose from 184 MiB to 844 MiB by 125 s, and to 2.6 GiB at 155 s, while `frequent_ss_items` groups `store_sales`' four years.
- **Stages:** `max_store_sales`' streamed join (0–124 s), `best_ss_customer`'s (124–140 s), `frequent_ss_items`' (140–174 s), then the main query.
- **Directory reads:** each read `store_sales`' row-ID directory whole (11,252 chunks).

## Not covered

- **The 60 s deadline:** Q23 at SF1 still exceeds it on this fixture, reading `store_sales` three times from flash.
- **Larger cross products** keep the eager join.
- **The PostgreSQL differential corpus** was not run locally; see the PR's CI.
- **Review:** human review is pending.
