# Spec

2026-11-30; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Outer items inside a branch (`planSnowflakeShape`)

An outer item (the NULL-supplying side of a LEFT JOIN) was admitted only when each equality of its own ON joined it to the fact. Its partner may now be another item. The ON's equalities must all join the outer item to that one partner, which must be:
- the fact, as before: a leaf dimension that NULL-extends unmatched fact rows (`starDimension.outer`);
- or an inner item that no other item joins the outer item to (it has no other neighbour). The outer item is then a leaf below its partner, in the partner's branch.

Otherwise the shape is rejected, as before. That covers a partner that is itself an outer item, an ON that joins two tables, and a non-equality between two tables.

**Correctness:** the outer item's ON reads only it and its partner, so the inner joins around it reassociate: `(A ⋈ B) ⟕ C = A ⋈ (B ⟕ C)` when the LEFT JOIN's condition reads only `B` and `C`.

## The branch's own join (`snowflakeBranchPlan`)

A branch with outer members joins its root and inner members first, as before:
- each item's filters stay pushed into its scan;
- tree edges and conditions among those items are conditions of the last inner item.

Each outer member then follows as a LEFT JOIN, `nullable`:
- **ON:** its tree edges and its own ON filters;
- **pushed:** its own filters, as the eager join pushes them.

The branch runs as before, either as its own streamed snowflake (where the outer member joins that join's fact) or through the eager join (`runJoin`).

**Conditions on an outer member** stay out of the branch's join, and are residuals of the whole shape, checked on complete rows after the extension: WHERE conditions, and a later inner join's ON. (The caller re-checks WHERE, but not ON.)

## Date arithmetic in residuals (`snowflakeGuardedPredicate`)

A comparison operand in a residual may be a date column `+` or `-` an integer literal, or an integer literal `+` a date column. Each such operand is recorded as a guard (`snowflakeDateGuard`): its item, column and offset in days.

The shape is rejected when a guard's item is the fact. Checking it would read the fact twice.

**The check:** before any dimension or fact row is read, `streamJoinPages` reads each guard's item through the filters the eager join pushes into that item's scan (`joinItem.pushed`). It confirms that no non-NULL date plus the offset leaves the date32 range.
- **Why it is exact:** every plan reads the item through at least those filters, so if no such row is out of reach, no plan's evaluation fails.
- **On an unsafe date:** the streamed join falls back to the eager join (`eager_join_fallback`, reason `date_arithmetic_range`), which keeps its own evaluation order, results and errors.

Single-item filters and conditions of an outer item's ON keep the existing rule. Other arithmetic, casts and functions stay eager.

## Equalities between two branches

An equality between columns of two inner branches stays a residual on complete rows, as before. Examples are Q72's `d1.d_week_seq = d2.d_week_seq`, where `d1` is in the `catalog_sales` branch and `d2` joins `inventory`, and TPC-H Q5's `c_nationkey = s_nationkey`. The planner records each such equality (`snowflakeCrossKey`) when:
- it is not a tree edge;
- neither column is the fact's;
- neither item is an outer item.

Every complete row holds one row of each inner dimension and must pass the equality. So a dimension row whose value no row of the other side has, or that is NULL, joins nothing. Both steps below drop only such rows.

**Sideways reads (`snowflakeSidewaysPlan`):**
- **When:** one side has no filter or condition of its own (`starDimensionConstrained`), and the other has.
- **Order:** the unconstrained side is prepared after the other, through the other's values. That is `col IN (…)`, built as the fact's key demand is (`keyDemandExpr`), so Search reads it as a union.
- **Where the filter goes:** into the dimension's scan, or, for a branch, into the pushed filters of the member holding the column. The branch's own join, or its own streamed snowflake, then reads only those rows and derives its key demand from them.
- **When it is skipped:**
  - a spilled source;
  - a value without an exact key;
  - more values than the key demand's term limit (`demandTermLimit`).
- **Bookkeeping:** a dimension read sideways is not also a source, and is no longer `unfiltered`. The count is the plan's `sideways_filters`.

In Q72 at SF1, `d2` reads only the dates of `d1`'s weeks, so the demand restricts `inventory` to them. At SF 0.1, `catalog_sales` is the fact and `inventory` is in `d2`'s branch, which then reads only those dates. The eager join reached them by joining `d1` to `d2` before looking up `inventory`.

**Reduction (`reduceSnowflakeCrossKeys`):**
- **What:** once every dimension is prepared, and before the fact's key demand is derived, each side keeps only rows whose value the other side's rows have.
- **When it is skipped:** for a spilled dimension, and for a value without an exact key.
- **Bookkeeping:** a reduced dimension is no longer `unfiltered`. The count dropped is the plan's `cross_key_dropped`.

## Not covered

- **Q72's time:** it still reads part of `inventory` from flash on the SF1 fixture.
- **Other shapes:** an outer item whose partner is itself an outer item, and arithmetic other than date ± integer literal.
