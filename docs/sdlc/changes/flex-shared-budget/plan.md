# Plan

2026-11-29 (base main `60a66a0e`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. Read the budget's accounting (rows, and key bytes at the prefix length plus 19 per key) and its uses. Check the Flex server's `search-max-search-results` (1,000,000).
2. Add `flexSharedFor` and `flexSharedCandidatesMax`, and use them in `flexReaderPlan`, `sharedFlexCandidates` and `flexAggregateCandidates`.
3. Add `flex_shared_budget_test.go`:
   - the budget of unknown, small and TPC-DS SF 0.1 and SF1 tables;
   - Q78's 576,000 candidates with a long snapshot prefix, admitted by the new budget and refused by the default one;
   - the limit at 1,000,000;
   - tests that shrink both budgets.

   Update the two tests that shrink `flexSharedCandidates`.
4. Run the unit-only suite, and the Flex, join and aggregate integration tests on a Software RAM fixture with verified 4x QPF.
5. On SF1 Flex, profile the failing TPC-DS queries with builds of main with and without the change, alternating which runs first, and compare rows read and Redis commands.
6. Run all 99 TPC-DS queries at SF 0.1, where no table exceeds 1,048,576 rows.
