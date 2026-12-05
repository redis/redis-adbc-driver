# Specification

2026-12-05; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Where the windows apply (`flexReaderPlan`, `go/join_star_candidates.go`)

`flexReaderPlanOn` takes a `prove` flag. Only with it does it read the table's
row sequence and count row-ID windows (`flexCandidatesOverBudget`) before its
candidate fetch. Without it, the fetch (`fetchCompleteFlexCandidates`) decides
alone, as before #833.
- **`flexReaderPlan`** passes `e.outer == nil`. So the parallel join readers
  (`scanParallelStarFacts`, `parallelTableRows`) of a correlated subquery's
  streamed join (`subqueryRows` sets `outer` only for a correlated subquery)
  skip the windows, while every other execution keeps them.
- **The snowflake fact prefetch** (`startFactPrefetch`) passes `true`. It runs
  only under `largeFactDemand`, which already requires `e.outer == nil`.
- **The partitioned aggregate** (`flexAggregateCandidates`) is unchanged.

This is the same signal `largeFactDemand` and `demandTermLimit` use to keep a
correlated run's fact key demand at `maxUnionTerms`: a correlated run repeats
for each distinct set of outer values, so each fixed per-run cost repeats.

## Why skipping is safe

The windows only ever prove a refusal. Their "may fit" outcome, an
inconclusive window and a missing row sequence all fall back to the same
fetch. Without them, a set over its budget is refused by that fetch, as
before #833, and the reader reads exact-directory ranges. Rows, row order,
the complete predicate checked on every row, and the result are the same
either way. Only Redis work changes.

A correlated run whose filter is broad loses the early refusal. Such a run
repeats a broad fact read for each outer row, with or without the proof.

## Diagnostics

`flex_window_counts` and `flex_window_refusals` no longer include correlated
runs. For SF1 Q2 the count falls from 2,764 to 4: the outer join's `part`
read (200,000 row IDs, 4 windows).

## Tests

- **Integration (Flex):** `TestSQLFlexCorrelatedJoinKeepsDemandLimit` now
  also counts the FT.SEARCH calls whose query has `flexWindowQuery`'s form,
  with windows of 512 row IDs (`partsupp`'s 6,000 rows span 12). Its 30
  correlated runs must send fewer window counts than there are runs. Rows must
  still equal the eager join's, as before.
- **Unchanged:** `TestSQLFlexSnowflakeSharedCandidates` (the uncorrelated
  reader's windowed refusal), `TestSQLFlexSnowflakeFactPrefetch`, and the
  `flex_window_counts_test.go` unit tests.
