# Specification

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Splitting (`flexUnionBatches`, `go/flex_union_batches.go`)

A complete Flex candidate query is split into batch queries only when the
batches together match exactly its rows, each in one batch.

**The query must be an intersection.** The query is scanned with `\`
escaping the next byte, quoted text skipped, and `(`/`)`, `[`/`]` and `{`/`}`
matched as pairs. It is not split if:
- a bracket is unmatched or mismatched, or a quote is left open;
- `|` or `~` appears outside every bracket.

**The union must be a standalone conjunct.** A candidate group is a top-level
`( … )`:
- It starts the query or follows a space, and ends the query or precedes a
  space. So a negated (`-(`), optional (`~(`) or field-scoped (`@f:(`) group
  is never one.
- Its content, split on ` | `, consists only of `@field:[lo hi]`:
  - all on one field;
  - with integer bounds, `lo ≤ hi`, within ±2^53.
- Identical alternatives are dropped. The rest, sorted, must be disjoint:
  each `lo` is above the previous `hi`.

**Choosing and splitting.** The group with the most alternatives is split, if
it has at least `2 × flexUnionBatchTerms` (512). Each batch query is the text
before the group, then `(` and at most 256 of its alternatives, in ascending
order, joined by ` | `, then `)` and the text after the group.

**Why the batches are exact.**
- The query is pre ∩ (r1 ∪ … ∪ rn) ∩ post, which equals the union over batches
  B of pre ∩ (∪B) ∩ post.
- A managed row's HASH holds one value of the field, so it lies in at most one
  disjoint range, and so in at most one batch.
- Integer bounds within ±2^53 are exact doubles, so Search sees the same
  disjoint ranges.

`unionQuery` and `integerRunUnionQuery` write key unions in this form.
Unions of other values, such as decimals, `inf`, exclusive bounds, TAG unions,
or a `widenMissing` group, aren't split.

## Batched reads (`completeSnapshotSearch`)

The complete-candidate Search call (`FT.SEARCH … NOCONTENT LIMIT 0 n`, with
FT.INFO proofs before and after) is now `completeSnapshotSearchOnce`.
`completeSnapshotSearch` calls it once for a query that isn't split.
Otherwise:
- **Running.** It calls it for each batch, `flexUnionWorkers` (6) at a time.
  Each batch has the same `n` and its own proofs. Batches not yet started
  are skipped once one has failed.
- **Errors.** Any error other than Search's own result-limit refusal fails
  the read, whichever batch it came from. The limit refusal
  (`errCompleteSnapshotLimit`) is returned only when every failure was one.
- **Warnings.** A batch reply with a warning is returned as the reply.
  Callers reject it as a partial reply, as before.
- **The merged reply** is a RESP3-shaped map:
  - `total_results` is the sum of the batch counts. The batches' rows are
    disjoint, so this is the query's count.
  - `results` holds the batch keys when that count is at most `n`.
    Otherwise it is empty: every caller then refuses the read (the budget) or
    rejects it (an exact count), as it did when one reply held only `n`
    keys.
  - A batch finishing after the counts so far exceed `n` drops its keys at
    once. So at most `n` keys, plus the replies still in flight, are held.

All the callers get it, unchanged:
- the shared fetch for parallel readers (`fetchCompleteFlexCandidates`);
- the count-then-fetch reads (`openFlexSnapshotCandidatesCounted`);
- the candidate counts (`completeFlexCandidateCounts`).

Batches share the connection's pool. A small user `pool_size` only queues
them, within go-redis's pool timeout (5 minutes plus a second by default).

## Unchanged

These don't change:
- **Planning:** demand limits, the choice of plan and the union text.
- **The candidates:** budgets, visibility and directory proofs, and the
  per-row predicate check.
- **Other cases:** RAM mode; Flex unions below 512 alternatives; queries of
  any other form.

## Acceptance

- **Splitting.** It splits only the exact form above. It keeps the text before
  and after the union, and drops duplicate alternatives. It refuses each
  unsafe form: too few terms, top-level OR, negated, optional or field-scoped
  groups, unseparated text, widened unions, two fields, overlaps, non-integer,
  infinite, exclusive, inexact or reversed bounds, unbalanced or mismatched
  brackets, open quotes and TAG unions. With the disjointness check removed,
  the overlap case is split and the test fails.
- **Batched reads.** Against a fake index evaluating each query literally,
  the batched read of a 1,200-term union equals the single query: the same
  count and keys, in 5 batches of at most 256 terms, 2–6 at a time. It also
  covers:
  - the count probe (`n = 0`), and a fetch whose count exceeds `n` (no keys,
    and rejected by `completeSnapshotIDsWithin`);
  - a warning in one batch;
  - a lost reply taking precedence over a limit refusal, and every batch
    refusing its limit.

  With batching disabled, the call-count, batch-size and over-`n` checks fail.
- **Through SQL, against Redis.** A Flex two-table join with a 1,000-key
  demand returns the exact count and sum. It runs as a parallel streamed star
  join over shared candidates, and sends no `FT.SEARCH` of more than 256
  terms, with at least 4 batches. With batching disabled, it sends one
  1,000-term search and fails.
- **Existing suites pass.**
- **SF1 Flex.** Q9 validates against DuckDB, faster than its parent build.
