# Intent

Requested 2026-11-30 (UTC) in a development session ("Fix OOMs first", then "open github and jira issues as needed"). This change addresses the memory failure of [#702](https://github.com/redis/redis-adbc-driver/issues/702) (TPC-DS SF1 Q23) on Software Flex. Base: main `66d37419`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Q23's `best_ss_customer` WITH query joins `store_sales` to `customer` and to the single row of `max_store_sales`. No condition relates that row to the other two; only the `HAVING` reads it:

```sql
best_ss_customer AS (SELECT c_customer_sk, sum(ss_quantity*ss_sales_price) ssales
                     FROM store_sales, customer, max_store_sales
                     WHERE ss_customer_sk = c_customer_sk
                     GROUP BY c_customer_sk
                     HAVING sum(ss_quantity*ss_sales_price) > (50/100.0) * max(tpcds_cmax))
```

The streamed star and snowflake joins refuse any item that no equality joins: a cross product. So this join ran as the eager join, which holds every joined row before the aggregate reads them. On the SF1 Flex fixture, a heap profile showed 3.1 GB in use, 82% of it in decoded rows under that eager join, and the client was OOM-killed at its 8 GiB limit.

A cross product with one row, or a few, is a dimension that every fact row matches.

Outcome wanted: a small in-memory relation that no condition relates to other items joins a streamed snowflake as such a dimension, instead of making the whole join eager.

Scope:
- `planSnowflakeShape` only.
- No change to results, to joins with outer items, or to cross products with larger relations.
