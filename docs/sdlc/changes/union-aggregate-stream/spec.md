# Spec

2026-11-30; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## An aggregate over a derived UNION ALL (`streamedUnion`)

**The consumer** (`unionAggregateConsumer`) is a SELECT whose only FROM item is a derived set operation, and which aggregates: an aggregate function, `GROUP BY` or `HAVING`. It has no window function, `DISTINCT`, grouping sets, `QUALIFY` or set operation of its own.

**The derived table:** while that SELECT plans its FROM, `materialize` keeps the derived table a lazy view (`lazyView.streamOnly`) instead of running it, when:
- its WITH-fact rule allows a single consumer (`cteAllowsFacts`);
- every operator is `UNION ALL` without `ORDER BY` or `LIMIT` (`streamedUnionSafe`);
- every branch is a plain SELECT: no aggregate, window, `DISTINCT`, grouping, `HAVING`, `QUALIFY`, ordering, limit, correlated or set-returning item, recursion, lazy relation or view.

A union the existing deferred UNION admits (plain branches) keeps that path, unchanged.

**Scans** (`scanStreamedUnionPages`, in `scanPages`):
- **Branch order:** each branch runs in order through its own `prepareScan`; a join streams through its streamed shape (`streamJoin`).
- **Rows:** each row's select list is evaluated, and converted at each `UNION ALL` to that operator's column types, as `runSetOp` converts them.
- **Consumer WHERE:** it is checked on the union's rows. Nothing is pushed into a branch, so every branch row is computed as when materialized, in the same order, and evaluation errors arise as before.
- **Fallbacks:** a request that needs more than a plain scan (keys, ranges, ordering, limits, late projection, retained execution) returns false. `runView` then collects every streamed row, as the materialization did, and the caller re-checks its residual. Other readers of the view go through `runView` too.

## Distinct branches of UNION, INTERSECT and EXCEPT

In `runSetOp`, an operation without `ALL` runs each branch through `distinctSetRows` (from [#741](https://github.com/redis/redis-adbc-driver/pull/741)):
- **Streaming:** the branch's rows stream, a join a page at a time, and each distinct row is kept once.
- **Conversion:** exact duplicates convert alike, and the combined rows are still made distinct after conversion to the operation's types, as before.
- **Other branches:** a branch that does not stream (aggregates, windows, ordering, limits, nested set operations, plain in-memory relations) runs as before, through `runSelect`.
- **`ALL` forms** keep every branch row.

## Not covered

- **Other readers of a derived `UNION ALL`,** such as joins and plain projections, and predicate pushdown into branches with a WHERE or joins.
- **Q14's time:** it still reads about 9.8M rows at SF1 and is flash-bound on the SF1 fixture.
