# Plan

2026-12-04 (base main `83405912`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. From #801's diagnostics and the code, find why Q3.1 read all of `lineorder`. Its demand's complete set, about 1.23M rows, exceeds `flexSharedFor`'s cap at Search's result limit.
2. Add `flexSearchResultLimit`, `flexUnionBatchesFor` and `flexUnionSplittable` to `flex_union_batches.go`. Split over the limit in `completeSnapshotSearch`, with per-batch LIMIT and its over-limit refusal.
3. Add `flexSharedSplitFor` and `flexSharedCandidatesSplitMax` to `snapshot_flex_budget.go`. Retry `flexReaderPlan`'s refused set under it, passing the budget to `sharedFlexCandidates`.
4. Add unit tests that fail without each part, and a Flex integration test with scaled-down limits (`join_star_candidates_integration_test.go`).
5. Run the unit-only suite, `gofmt` and `go vet`, and the Flex SQL integration tests on a dedicated Flex test database with verified 4x QPF.
6. On an EC2 host with #801's profile, load SSB SF1. Run Q3.1 in fresh clients with libraries built from main with and without the change, alternating which runs first.
7. Time the Search steps of Q3.1's demand directly. The first version retried a refused set as batches; its whole first evaluation took about half of Q3.1's 45 s. Start a large table's splittable read as batches instead, after timing one query against parallel batches for sets within the limit. On a refusal, count and fetch within `flexSharedFor`, so a skewed union is not split again.
8. Rebuild, rerun the tests, and time Q3.1 again in fresh clients.
9. Run the whole SSB SF1 suite with the change and with main, the change first, and compare each query's time, plan and rows read.
10. Record the results in [validation](validation.md). Clean up the EC2 resources and record their cost.
