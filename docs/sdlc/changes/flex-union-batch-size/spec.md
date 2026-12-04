# Spec

2026-12-04; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Batch size: `flexUnionBatchSize`

A split key union's batches (`flexUnionJoin`) were fixed at 256 ranges. Their size now depends on the union and on the rest of the query, which every batch repeats:

- **Target:** about `flexUnionRounds` (8) batches per Search worker (`flexUnionWorkers`, 6), so `ceil(n / 48)` ranges for a union of `n`.
- **Floor:** at least `flexUnionBatchTerms` (32) ranges, and at least as many as the rest of the query's `|` operators. Repeating the rest of the query then at most doubles the union's terms. A backslash escapes the next byte, and quoted text is skipped.
- **Cap:** at most `flexUnionSplitTerms` (256) ranges, as before.
- **Even batches:** a union is cut into as few batches as the size allows, in key order, their sizes differing by at most one. Before, the last batch held the remainder.

Where the splits apply:
- **Within Search's result limit** (`flexUnionBatches`): a union is split only from `2 * flexUnionSplitTerms` (512) alternatives, as before.
- **Over the result limit** (`flexUnionBatchesFor`): batches are at most the size the limit needs, `ceil(n / ceil(rows / (limit/2)))`, and at most `flexUnionBatchSize`.
- **Unchanged:** which queries split (`flexUnionSplit`, `flexUnionSplittable`), batch exactness, the 6 batches read at a time, the order batches start in, per-batch index proofs and LIMIT, merged counts, the over-limit refusal of a skewed batch, budgets (`flexSharedFor`, `flexSharedSplitFor`), key-demand limits and every non-Flex path.

`completeSnapshotSearch` already starts the next batch as soon as one of the 6 finishes. With about 8 batches per worker, a costly part of the key range is spread over the workers instead of being one batch's work. The floors keep the fixed cost of a batch, and of the rest of the query it repeats, from growing with the batch count.

## Where it applies

Every complete Flex candidate read of a split key union: parallel star and snowflake readers' shared candidates (`flexReaderPlan`) and any other `completeSnapshotSearch` caller. A table of more than 2,000,000 rows reads under a 2,000,000-row split budget (`flexSharedSplitFor`), so over the limit. On TPC-H and SSB SF1:

| Read | Ranges | Other union in the query | Before | After |
|---|---:|---|---|---|
| TPC-H Q5, `lineitem` ASIA suppliers (over the limit) | 1,608 | none | 7 × 256 (last 72) | 48 × 33–34 |
| TPC-H Q9, `lineitem` parts (over the limit) | 10,037 | none | 40 × 256 (last 53) | 48 × 209–210 |
| TPC-H Q7, `lineitem` suppliers (over the limit) | 743 | none | 4 × 185–186 | 24 × 30–31 |
| TPC-H Q7, `orders` customers | 11,099 | none | 44 × 256 (last 91) | 48 × 231–232 |
| TPC-H Q2, `partsupp` EUROPE suppliers | 1,599 | 743 part ranges | 7 × 256 (last 63) | 7 × 228–229 |
| SSB Q3.1, `lineorder` ASIA suppliers (over the limit) | 350 | 72 date ranges | 4 × 86–88 | 5 × 70 |

The ranges are the probes' demands, from the DuckDB source ([validation](validation.md#search-batches)). The other unions are inferred from the suite's command counts and Q2's Search cost.

Unions under 512 ranges within the limit stay one query.

## Tests

- **No Redis:**
  - `TestFlexUnionBatchesSplitsOnlyExactKeyUnions`:
    - 600 terms make 19 batches of at most 32.
    - With a 520-term union in the rest of the query, they make 3 batches; with a 40-term one, 16.
    - 4,800 terms make 48 batches.
    - Quoted and escaped bars are not operators.
    - Unions of fewer than 512 alternatives, and every inexact form, are not split.
  - `TestFlexUnionBatchesForSplitsOverResultLimit`:
    - Over the limit, SSB Q3.1's 350 ranges, with its 72 date ranges in the rest of the query, make 5 batches of 70.
    - A 90-range union makes as many batches as the limit needs (3 or 4).
    - 1,924 terms alone make 47.
  - `TestCompleteSnapshotSearchBatchesMatchOneQuery`: 1,200 terms read as 38 batches return exactly one query's reply. A lost reply in the first round still comes before another batch's result-limit refusal.
- **Flex integration:**
  - `TestSQLFlexKeyUnionBatches` reads its 1,000-key demand as 32 batches of 31–32 keys, none over 32.
  - `TestSQLFlexSnowflakeFactPrefetch` (from main, #825) finds the prefetched fact's demand as an FT.SEARCH of at least half of `flexUnionBatchTerms` union terms. It had looked for at least 100, which main's batches of about 250 reached and the rule's 31–32 do not. Its assertion, that the fact's union starts before the last dimension's final read, is unchanged.
  - `TestSQLFlexStarSplitsCandidatesOverResultLimit` is unchanged.

## Not covered

- **Unions under 512 ranges within the limit** stay one query. Splitting them was not measured.
- **Batch order:** batches start in key order. A costly last range still ends the read, bounded by one batch.
- **Batch cost** is estimated from range counts and the rest of the query's operators, not from Search's actual cost per range, which varies by index state and key value.
