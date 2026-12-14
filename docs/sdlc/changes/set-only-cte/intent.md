# Intent

Requested 2026-11-29 (UTC) in a development session ("keep on working to finish all of it (get the queries working) and create prs when done"). This change covers [#716](https://github.com/redis/redis-adbc-driver/issues/716) (TPC-DS SF1 Q95) on Software Flex. Base: main `88a59736`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Q95 defines a WITH query that pairs each web order's lines with those of the order's other warehouses:

```sql
WITH ws_wh AS (SELECT ws1.ws_order_number, ws1.ws_warehouse_sk wh1, ws2.ws_warehouse_sk wh2
               FROM web_sales ws1, web_sales ws2
               WHERE ws1.ws_order_number = ws2.ws_order_number AND ws1.ws_warehouse_sk <> ws2.ws_warehouse_sk)
… WHERE ws1.ws_order_number IN (SELECT ws_order_number FROM ws_wh)
    AND ws1.ws_order_number IN (SELECT wr_order_number FROM web_returns, ws_wh WHERE wr_order_number = ws_wh.ws_order_number)
```

The driver materializes `ws_wh` once, collecting every row of its self-join. At SF1 that is millions of rows: the line pairs of 60,000 orders of 12 lines on average. On the SF1 Flex fixture the client was OOM-killed at its 8 GiB limit while building it.

Both references read `ws_wh` as a set: an `IN` subquery's result does not depend on how many times a value occurs, and the bodies here do not aggregate. A row of `ws_wh` occurs once for each pair of lines with that order and pair of warehouses, so most of its rows are duplicates.

Outcome wanted: a WITH query that every reference reads as a set is materialized without duplicate rows, keeping each distinct row once as the query's rows stream past, instead of collecting them all.

Scope:
- Non-recursive WITH queries of a SELECT.
- No change to results, or to WITH queries that any reference reads as a bag.
