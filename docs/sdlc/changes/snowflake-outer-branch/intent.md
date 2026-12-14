# Intent

Requested 2026-11-30 (UTC) in a development session ("Yes, fix Q72"). This change addresses the memory failure of [#712](https://github.com/redis/redis-adbc-driver/issues/712) (TPC-DS SF1 Q72) on Software Flex. Base: main `d9d9df0f`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Q72 joins `inventory` (11.7M rows at SF1) to `catalog_sales` and its dimensions, then LEFT JOINs `promotion` and `catalog_returns` to `catalog_sales`:

```sql
FROM catalog_sales
JOIN inventory ON (cs_item_sk = inv_item_sk)
JOIN warehouse ON (w_warehouse_sk=inv_warehouse_sk)
...
JOIN date_dim d1 ON (cs_sold_date_sk = d1.d_date_sk)
JOIN date_dim d2 ON (inv_date_sk = d2.d_date_sk)
JOIN date_dim d3 ON (cs_ship_date_sk = d3.d_date_sk)
LEFT OUTER JOIN promotion ON (cs_promo_sk=p_promo_sk)
LEFT OUTER JOIN catalog_returns ON (cr_item_sk = cs_item_sk AND cr_order_number = cs_order_number)
WHERE d1.d_week_seq = d2.d_week_seq AND inv_quantity_on_hand < cs_quantity
  AND d3.d_date > d1.d_date + 5 AND ...
```

The streamed snowflake join refused it twice:
- **An outer item** was admitted only when its ON joins the fact. Here the fact is `inventory`, and both outer items join `catalog_sales`, the root of one of its branches.
- **Date arithmetic** in a residual (`d1.d_date + 5`) was refused: it fails for a date within five days of the date32 range, and the streamed join evaluates residuals on other rows than the eager join, so it could raise an error the eager join does not.

So Q72 ran as the eager join, which holds every joined row before the aggregate reads them. On the SF1 Flex fixture, a heap profile showed 1.7 GB in use after 240 s, rising, and the client was OOM-killed at its 8 GiB limit.

Once Q72 streamed, at SF 0.1 it read 7× the rows of the eager join. The eager join joined `d1` to `d2` by week before looking up `inventory`. The streamed join checked that equality only on complete rows, so it read every `inventory` date.

Outcome wanted:
- A LEFT JOIN whose ON joins only one inner table of a branch stays a LEFT JOIN within that branch's own join, so the join streams.
- An equality between two inner branches restricts their reads and rows before the fact's key demand is derived.
- A residual's date ± integer streams when no operand date can reach the date32 range. Otherwise the eager join runs, with its results and errors.
- Results and evaluation errors stay as with the eager join.

Scope:
- `planSnowflakeShape`, `snowflakeBranchPlan`, and `streamJoinPages` before and after preparing its dimensions.
- No other arithmetic, and no outer item joined to the fact through another outer item.
