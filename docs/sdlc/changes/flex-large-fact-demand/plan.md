# Plan

2026-11-29 (base main `5959fb17`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. On the TPC-DS SF1 Flex fixture:
   - Profile the failing TPC-DS queries with a local build that records every planning stage's diagnostics.
   - Find the stages that read a large table whole.
   - Measure Search unions of 1,000 to 16,384 numeric point terms on `customer_demographics`.
2. Add `flex_large_fact_demand_test.go`: limits for Q18's tables, a foreign-key fact, small facts and missing counts, and a 7,062-key demand that is built and pushed with Flex, but not for an unfiltered dimension, a correlated subquery or RAM. Run it with the demand limit ignored and record the failure.
3. Add `join_snowflake_large_branch_test.go`: a Q85-shaped join whose second large table must join the small table's branch, and whose streamed rows must equal the eager join's. Run it without the tree rule and record the failure.
4. Implement `flexFactDemandLimit` and the dimension's `demandLimit`, and let `unionTerm` accept such a demand. Then add the tree rule in `planSnowflakeShape`.
5. Run the unit-only suite.
6. Run all 99 TPC-DS queries at SF 0.1 and compare each query's rows read with an earlier run. Run a same-fixture A/B against a build of the same tree without the change, for the queries whose plans or times changed.
7. On SF1, run focused harness A/Bs for Q18 and Q85.
