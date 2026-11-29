# Spec

2026-11-29; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Set-only WITH queries (`noteInlineFacts`)

`recursionCheck`'s probe already counts every reference to a WITH query in its statement, the main body and the other WITH queries, with inner WITH lists shadowing its name. It now also counts the references that are set references:
- The reference is a table of the first FROM item or of a later join item, not LATERAL, of a subquery body of an `EXISTS`, `[NOT] IN`, `ANY` or `ALL`.
- That body is a `setSemanticsBody`: it has none of the following:
  - a set operation, a WITH list, `GROUP BY` or grouping sets, `HAVING`, `QUALIFY` or `WINDOW`;
  - `DISTINCT ON`, `VALUES`, a table function, `LIMIT` or `OFFSET`;
  - an aggregate, window or set-returning function in its select list or `ORDER BY`.

Duplicates of such a table's rows only repeat the body's rows, and those operators use the body's rows as a set. So the body's result is unchanged when the table has no duplicate rows.

A non-recursive, non-data-modifying WITH query whose references are all set references, and that has at least one, is set-only (`execCache.setOnly`). Anything else is a bag, as before. This includes a reference in the main FROM, in a scalar subquery, in a derived table inside such a body, or in a body that aggregates.

## Materialization (`distinctSetRows`)

A set-only WITH query is materialized without duplicate rows:
- **Streaming:** its rows stream from the scan, a join a page at a time through its streamed shape (`scanPages` with `streamJoin`).
- **Duplicates:** each row's select list is evaluated, and a row is kept only the first time its values occur. Rows compare as set operations compare them (`rowKey`: NULLs are equal).
- **Budget:** each kept row is charged to the statement's retained-row allocation.

A WITH query whose plan does not stream is materialized as before. That covers aggregates, windows, `ORDER BY`, `LIMIT`/`OFFSET`, `DISTINCT`, set operations, correlated subqueries, set-returning functions and a late projection. A join that has no streamed shape still streams through `scanPages`'s materializing fallback, and is then reduced to distinct rows.

## Not covered

- **Projection:** columns that no reference reads are kept, so a row is distinct by all of its columns: `ws_wh` keeps one row per order and pair of warehouses.
- **Other set references:** `UNION` (distinct) and `INTERSECT` bodies, and references in derived tables, still read their WITH query as a bag.
