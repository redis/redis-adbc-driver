# Intent

Requested 2026-11-30 (UTC) in a development session ("Yes, fix Q14"). This change addresses the memory failure of [#699](https://github.com/redis/redis-adbc-driver/issues/699) (TPC-DS SF1 Q14) on Software Flex. Base: main `bd31b25a`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Q14's two WITH queries each collected millions of joined rows before reducing them to a small result:

- **`avg_sales`** is `SELECT avg(quantity*list_price) FROM (<store_sales> UNION ALL <catalog_sales> UNION ALL <web_sales>) x`. Each branch joins a sales table to `date_dim` for three years.
  - The derived `UNION ALL` was materialized whole before the average read it: about 3M projected rows at SF1.
  - The deferred UNION of the driver streams only plain branches without WHERE or joins.
- **`cross_items`** joins `item` to a derived `INTERSECT` of three such branches, each projecting brand, class and category ids.
  - Each branch's rows were collected before the `INTERSECT` made them distinct: 1.7M for `store_sales`.
  - The result is a few thousand distinct tuples.

A heap profile of main on the SF1 Flex fixture showed the materialized union rows and the branches' joined rows holding the heap. Client memory rose to 6.8 GiB, and the client was OOM-killed at its 8 GiB limit in a run that got further.

Outcome wanted:
- An aggregate over a derived `UNION ALL` reduces the union's rows as the branches stream.
- `UNION`, `INTERSECT` and `EXCEPT` without `ALL` keep only each branch's distinct rows as they stream.
- Results and evaluation stay as before.

Scope:
- Derived set operations read by one aggregate, and set operation branches.
- No predicate pushdown into branches. No change to `ALL` set operations other than `UNION ALL` under an aggregate.
