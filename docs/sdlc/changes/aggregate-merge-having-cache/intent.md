# Intent

Requested 2026-11-30 (UTC) by the development session that fixed [#747](https://github.com/redis/redis-adbc-driver/pull/747) (streamed join residuals, TPC-DS Q48 on Software Flex). Base: main `19f08665`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

While auditing #747, the exact aggregate's merge shards looked like the same class of bug. [#747's spec](../star-residual-inlist-race/spec.md#not-covered) recorded it as unverified.

**The suspected cause:**
- `partitionedAggregate` (`go/partitioned_aggregate.go`) merges its spilled tuples in 16 hash shards, each on its own goroutine.
- Every shard called `reduceTupleRuns` on the statement's one executor, so they all evaluated `HAVING` with one `execCache`.
- Only `HAVING`'s uncorrelated subqueries were made safe for this: they are evaluated once, before the merge, as values (`havingSubqueryValues`).
- `tupleHavingExpr` also admits OR and untyped literals. Every OR evaluation writes `execCache.inLists` on first use (`evalInList`), and a long list's hash set and type checks are built lazily. An untyped literal operand of arithmetic writes `execCache.literalTypes`.

**Found:** the race is real.
- A focused test on main's code aborts with `fatal error: concurrent map writes` in `evalInList` or `buildInList`, with or without `-race`.
- Under `-race` it reports data races in the IN-list and literal-type paths.
- One run returned 13 of 32 expected groups, with no error: a shard read a half-built shared hash set.

No user query has been seen failing this way. The exact (partitioned) aggregate serves single-table `GROUP BY` aggregates of 65,536 rows or more, and smaller ones after Search refuses an aggregation for `MAX_AGGREGATE_GROUPS`. It runs on RAM and on Software Flex managed tables. Any `HAVING` there with an `OR` (including `IN (…)`), or with an untyped literal next to `+`, `-`, `*` or `/`, reaches the race.

**Outcome wanted:**
- Merge shards never share mutable statement-cache state.
- Results and evaluation errors stay as before, including the once-per-statement evaluation of `HAVING`'s uncorrelated subqueries.

**Scope:** the exact aggregate's merge shards only. Other parallel evaluation paths are not changed; see [spec](spec.md#not-covered).
