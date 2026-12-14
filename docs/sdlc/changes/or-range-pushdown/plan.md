# Plan

2026-11-28 (base main `43e7bf78`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. On the TPC-DS SF1 Flex fixture, measure Q28's candidate counts in Search for its full predicate and for its quantity range alone. Measure the serial candidate scan's read rate, and the cost of the union with half-open and with closed ranges.
2. Add `or_pushdown_test.go`:
   - the Q28 shape and an `OR` of `AND`s pushed as unions;
   - unsafe disjunctions kept as residuals;
   - the same-column `OR` unchanged;
   - `mergeRangeTerms` cases: closed, exclusive, multi-term, exact-decimal, empty and pass-through.

   Run them before each part exists, and record the failures.
3. Implement `disjunctionTerm` and `orDisjuncts`, then `mergeRangeTerms` with exact bounds, and update `TestNaNPushdown`'s merged expectation.
4. Run the unit-only suite.
5. Run Q28 on SF1 with this change and with main.
6. Run all 99 TPC-DS queries at SF 0.1, then an A/B against main for range-heavy queries.
7. After the PR's ordinary Go shards failed in CI:
   - update the integration expectations of two same-field ranges to their intersection;
   - add unit cases for numeric row comparisons, record their failure, and check `keysetBound` before `disjunctionTerm`;
   - add a unit case for a row `IN` list longer than `maxUnionTerms`, record its failure, and cap `disjunctionTerm` at that limit;
   - run the ordinary and snapshot suites on a local Software RAM fixture with verified 4x QPF.
