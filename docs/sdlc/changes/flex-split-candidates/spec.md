# Spec

2026-12-04; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Split budget: `flexSharedSplitFor(m, query)`

A parallel reader's shared budget for `query`:
- `flexSharedFor(m)` when:
  - `m`'s row count (`starRows`) is unknown;
  - or `query` has no splittable key union (`flexUnionSplittable`);
  - or half of `m`'s rows is at most `flexSharedFor(m)`'s rows;
  - or `flexSharedCandidatesSplitMax` is no larger than it.
- Otherwise `min(rows/2, 2,000,000)` rows, with key bytes in the same proportion as `flexSharedCandidatesSplitMax`: 256,000,000 bytes for 2,000,000 rows.

`flexSharedCandidatesSplitMax` is twice `flexSharedCandidatesMax`. It bounds one materialization's client memory: its ID set and sort, as before. Search's reply size is bounded by the batches instead.

At SSB SF1, `lineorder` (6,001,171 rows) gets 2,000,000. A table of 3M rows gets 1.5M, and one of 2M rows keeps 1,000,000. Only tables of more than 2,000,000 rows get a larger budget.

## Where it applies

`flexReaderPlan`, the shared candidate plan of a streamed star or snowflake join's parallel reader:
- **Budget:** its first evaluation fetches the complete set under `flexSharedSplitFor(view, query)` instead of `flexSharedFor(view)`. A large table's splittable query is therefore read as batches from the start. It is not first evaluated whole and refused: on the SSB SF1 Flex fixture, Q3.1's whole demand took 22.9 s to fetch 1,000,000 of its 1,226,959 keys.
- **Within the limit too:** a large table's splittable set of up to 1,000,000 rows is also read as these batches, instead of one FT.SEARCH (or 256-term batches). Parallel batches took no longer there: Q3.2's demand (208,374 rows) took 8.0 s as one query and 5.6 s as 4 batches.
- **Refusals:** when Search refuses the fetch's LIMIT, from its own lower result limit or a batch over it, the reader counts the set, then fetches it within `flexSharedFor(view)`. A skewed union is therefore not split again, and a set over 1,000,000 rows then reads exact-directory ranges, as before.
- **Unchanged:** partitioned aggregates (`flexAggregateCandidates`), `flexScanCandidates`, `flexSharedFor`, `flexFactDemandLimit`'s estimate, and every table of up to 2,000,000 rows.

## Batches over the result limit: `completeSnapshotSearch`

For a complete read of up to `n` keys:
- **At or under `flexSearchResultLimit` (1,000,000):** as before. A union of 512 or more alternatives runs as batches of 256; any other query runs as one FT.SEARCH.
- **Over the limit:** `flexUnionBatchesFor` splits the query's largest key union into `ceil(n / (limit/2))` batches, or more where that would put over 256 alternatives in one. Batches hold consecutive alternatives in key order. They are sized for half the limit, so a batch holding twice its share still fits.
- **Each batch** is an ordinary complete read with its own index proofs. It runs 6 at a time, with `LIMIT 0 min(n, limit)`.
- **Merging:** the rows are disjoint, so the merged count is the sum of the batches'. A batch whose count exceeds its own LIMIT, while the merged count fits `n`, returns `errCompleteSnapshotLimit`. This is the same refusal as Search's own: its keys cannot be returned in one reply.
- **Exactness:** the query splits only as `pre (r1 | … | rn) post`, where the union is a top-level conjunct and its alternatives are disjoint integer ranges on one field (`flexUnionSplit`). A HASH holds one value of that field, so each row matches at most one batch. Every candidate row is still resolved to its newest version and checked against the complete predicate.

## Tests

- **No Redis:**
  - `TestFlexSharedSplitFor`: the split budget's sizes and refusals.
  - `TestFlexUnionBatchesForSplitsOverResultLimit`: batch counts and sizes over the limit, and no split at or under it.
  - `TestCompleteSnapshotSearchSplitsOverResultLimit`: per-batch LIMIT, merged counts, and the over-limit refusal of a skewed union.
  - `TestParallelStarFlexSplitsCandidatesOverResultLimit`: a reader reads its demand as batches without evaluating it whole, and only its candidates, once each. A batch over the limit is followed by one count, and the reader falls back to directory ranges with correct rows.
- **Flex integration:** `TestSQLFlexStarSplitsCandidatesOverResultLimit`, with limits scaled down 1,000×. ASIA's even demand reads split candidates; EUROPE's skewed batch falls back. Both results match rows computed in Go.

## Not covered

- **Skewed unions:** a set whose densest consecutive keys exceed the limit in one batch still reads the directory, after spending the batches' Search evaluations and one count.
- **Sets over half of a large table, or over 2,000,000 rows,** read the directory, as before.
- **Search's result limit:** `flexSearchResultLimit` assumes the default. A site with a lower `search-max-search-results` refuses the batches' LIMIT, and the reader falls back as before.
- **Other readers** over the limit (partitioned aggregates, serial scans) are unchanged.
