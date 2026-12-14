# Spec

2026-11-28; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## OR across columns (`disjunctionTerm`)

In `planWhere`, a top-level conjunct that `unionTerm` does not answer, and that is an `OR` (not a row comparison or key demand), is pushed when every one of its disjuncts is a conjunction of comparisons `comparisonTerm` answers:
- Each disjunct's terms are intersected: `(t1 t2 …)`.
- The disjuncts are united: `((…) | (…) | …)`.
- The whole `OR` always stays in the residual, re-checked on the fetched rows. Each term matches a superset of its comparison's rows (some are widened to missing values or rechecked), so the union matches a superset of the `OR`'s rows.

Nothing is pushed for an `OR` with any part that `comparisonTerm` rejects, that has no rows (`noMatchQuery`) or whose constant fails to evaluate:
- an unindexed column;
- an arithmetic operand;
- `NOT`;
- a nested `OR`;
- more than `maxUnionTerms` (1,000) disjuncts, the limit `unionTerm` keeps. A longer literal row `IN` list is read whole, and its rows probe the list's hash set, as before.

The conjunct then stays a residual, as before. A same-column `OR` of equalities keeps its existing `unionTerm`. A row comparison, which the parser writes as such an `OR` (`a > x OR (a = x AND b > y)`), keeps its existing single range on its first item (`keysetBound`), which is checked first.

## One closed range per field (`mergeRangeTerms`)

Within a conjunction, applied to `planWhere`'s top-level terms and to each disjunct:
- **Merging:** plain range terms `@field:[lo hi]` of the same field are replaced by their intersection, at the first one's place.
- **Bounds:** each bound may be exclusive, `(`. Values compare exactly as decimals (`big.Rat`), with `±inf`. At equal values, the exclusive bound wins.
- **Empty intersections:** the field's terms are kept as written.
- **Other terms:** unions, tags, negations, widened or other shapes pass through unchanged.

The merged range matches exactly the rows of the terms it replaces, so the candidates are unchanged; only Search's evaluation is cheaper. Every caller still re-checks what it rechecked before.

Expectations of the two terms are now their intersection:
- `TestNaNPushdown`'s `x BETWEEN 2 AND 'NaN'`: `@x:[2 +inf]`.
- `TestSQLRowValuePushdown`'s row `BETWEEN` and bounded row comparisons: `@k1:[1 2]` and `@k1:[1 3] @k2:{a}`.
- `TestSQLScalarFunctions`'s `amt BETWEEN LEAST(-3, 0) AND ABS(-3)`: `@amt:[-3.000 3.000]`.

## Not covered

- An `OR` whose disjuncts read several tables, as in Q13, Q48 or Q85. Join planning decides those per table.
- Single-table aggregates on Flex still read their candidates serially, and the parallel aggregate does not admit `COUNT(DISTINCT)`.
