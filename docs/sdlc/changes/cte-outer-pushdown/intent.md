# Intent

Requested 2026-11-29 (UTC) in a development session ("keep on working to finish all of it (get the queries working) and create prs when done"). This change is a step towards [#713](https://github.com/redis/redis-adbc-driver/issues/713) (TPC-DS SF1 Q78) on Software Flex. Base: main `88a59736`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Q78 defines three WITH queries, `ss`, `ws` and `cs`. Each groups a whole sales table, anti-joined to its returns, by year, item and customer. The main query then keeps one year and joins the other two to `ss`:

```sql
SELECT … FROM ss
LEFT JOIN ws ON (ws_sold_year = ss_sold_year AND ws_item_sk = ss_item_sk AND ws_customer_sk = ss_customer_sk)
LEFT JOIN cs ON (cs_sold_year = ss_sold_year AND cs_item_sk = ss_item_sk AND cs_customer_sk = ss_customer_sk)
WHERE (coalesce(ws_qty, 0) > 0 OR coalesce(cs_qty, 0) > 0) AND ss_sold_year = 2000
```

[#732](https://github.com/redis/redis-adbc-driver/pull/732) pushes a WHERE conjunct that reads one WITH query reference into that query. It covered only qualified columns in FROM lists of inner joins, so none of Q78's WITH queries was narrowed. All three were materialized for every year: millions of groups. On the SF1 Flex fixture, the client was OOM-killed at its 8 GiB limit.

`ss_sold_year = 2000` reads only `ss`, the preserved side of both joins. Pushing it into `ss` drops exactly the rows that WHERE would drop. Every row that WHERE keeps has `ss_sold_year = 2000`, so only `ws` and `cs` rows of 2000 can join one: the same filter on their year drops no joined row.

Outcome wanted:
- In a FROM list with LEFT JOINs, push WHERE conjuncts on a preserved WITH query reference into it.
- Push their constants into a NULL-supplying one through its ON equalities.
- Resolve unqualified columns by the WITH queries' output names.

Scope:
- `ctePushdowns` only.
- No change to results, to RIGHT or FULL joins, or to FROM lists without a LEFT JOIN.
