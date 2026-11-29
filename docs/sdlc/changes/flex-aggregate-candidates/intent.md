# Intent

Requested 2026-11-29 (UTC) in a development session ("keep on working to finish all of it (get the queries working) and create prs when done"). This change covers [#707](https://github.com/redis/redis-adbc-driver/issues/707) (TPC-DS SF1 Q44) on Software Flex. Base: main `4ff23edc`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Q44 ranks items of one store by their average net profit, ascending and descending, among those above 90% of the store's average for rows without an address:

```sql
SELECT ss_item_sk item_sk, avg(ss_net_profit) rank_col FROM store_sales ss1
WHERE ss_store_sk = 4 GROUP BY ss_item_sk
HAVING avg(ss_net_profit) > 0.9 * (SELECT avg(ss_net_profit) rank_col FROM store_sales
                                   WHERE ss_store_sk = 4 AND ss_addr_sk IS NULL GROUP BY ss_store_sk)
```

The query has this derived table twice. On the SF1 Flex fixture, it read all 2,880,404 rows of `store_sales` four times, 11.5M rows in all. `ss_store_sk = 4` matches about 480,000 of them.

**`HAVING` kept the serial aggregate.** The partitioned aggregate admits a `HAVING` of aggregates, constants and comparisons only. Q44's has arithmetic and an uncorrelated scalar subquery, so the derived table ran the serial aggregate: 30.5 s for its 2.88M rows, against 15 s for the same scan partitioned.

**Flex partitions read every row.** With Flex, each partition of the partitioned aggregate reads its exact row-ID directory range and checks the filter on each row. The filter's Search candidates were not used, so the subquery's aggregate, and the derived table's without its `HAVING`, read all 2.88M rows.

Outcome wanted:
- Admit such a `HAVING` in the partitioned aggregate, evaluated as the serial aggregate evaluates it.
- With Flex, read a partitioned aggregate's complete Search candidates when they fit the shared candidate budget, split among its workers, as streamed joins do.

Scope: the partitioned aggregate only. No change to candidate budgets or results.
