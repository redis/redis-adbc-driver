# Intent

Requested 2026-11-28 (UTC) in a development session ("Yes, Q28"). This change covers [#703](https://github.com/redis/redis-adbc-driver/issues/703) (TPC-DS SF1 Q28) on Software Flex. Base: main `43e7bf78`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Q28 has six derived tables. Each is a scalar aggregate over all of `store_sales` (2.88M rows) with this filter:

```sql
ss_quantity BETWEEN 0 AND 5 AND (ss_list_price BETWEEN 8 AND 18 OR ss_coupon_amt BETWEEN 459 AND 1459 OR ss_wholesale_cost BETWEEN 57 AND 77)
```

Each filter matches about 36,000 rows (1.3%). On Flex, a single-table scan reads Search candidates when their complete set fits the scan budget of 131,072 rows; otherwise it reads the whole row-ID directory. Two things kept Q28 on the whole directory:
- **The `OR` was not pushed.** `planWhere` pushes comparisons, same-column `IN`/`OR` lists, `LIKE` prefixes and row bounds, but not an `OR` across columns. Only the quantity range reached Search, and its 137,515 candidates exceed the budget. Each subquery therefore read 2.88M rows serially, about 8k rows/s, and Q28 timed out.
- **The `BETWEEN`s were half-open.** With the `OR` pushed, each `BETWEEN` was still two half-open ranges, `@f:[lo +inf] @f:[-inf hi]`. On a Flex disk index each half walks most of the field's entries before they are intersected. Measured on the SF1 shard, the union's count took 6.5 s and its fetch 5.8 s per subquery; with closed ranges they took 0.9–1.3 s and 0.5 s.

Outcome wanted: push such an `OR` as an exact-superset Search union, and write each field's ranges in a conjunction as one closed range, without changing any result.

Scope:
- Index query construction in `planWhere` only.
- No change to candidate budgets, the scan paths or the aggregate.
