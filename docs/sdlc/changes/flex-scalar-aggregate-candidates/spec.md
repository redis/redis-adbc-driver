# Specification

2026-12-09; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Where it applies (`parallelAggregate`, `go/parallel_aggregate.go`)

The parallel aggregate runs eligible ungrouped COUNT/SUM/AVG/MIN/MAX
([directory aggregates](../issue-551-directory-aggregates/spec.md)). With
Flex on a native managed table (`flexSnapshotTable`), it reads exact
directory ranges. Before dividing them, the coordinator now calls the
grouped aggregate's `flexAggregateCandidates` with the original table
metadata, the filter's compiled Search query and the table's last row ID:
- **The windowed proof** (`flexCandidatesOverBudget`) and the **complete
  count** (`completeFlexCandidateCounts`) decide, as for the grouped
  aggregate. Neither applies to a query without Search terms (`*`, such as
  an overlay's, whose filters are not pushed with Flex) or to a table without
  a plain index.
- **Within the shared budget** (`flexSharedFor`: half the table's rows up to
  1,000,000, at least 524,288): the candidates are fetched once and cut into
  4,096-row chunks (`flexAggregateCandidateRows`).
- **Otherwise:** exact directory ranges, as before.

Before, each directory worker discovered the candidates itself
(`openFlexSnapshotCandidates` with its range as bounds): it counted the whole
filter and, within its own 131,072-row budget, fetched the whole set and kept
its range; over that budget it read its directory range. A set within a
worker's budget is now fetched once instead of once per worker, and a set
between the two budgets (Q2's) is read as candidates instead of directories.

## Candidate workers

- **Grant:** at most one worker per chunk (`acquireBounded`'s partitions are
  `min(last/1024, 32, chunks)`, at least 1).
- **One worker** reads the candidate chunks too. The serial aggregate it
  used to call discovers its own candidates under a worker's budget
  (`flexScanCandidates`, 131,072 rows), so it would read the whole directory
  for Q2's set.
- **Each chunk** is a scan request with `flexCandidates` set to the
  candidates' row-ID slice (`split`), the query `*`, and the complete SQL
  predicate as its residual. The scan resolves newest-version visibility,
  fetches the winning HASHes and checks the predicate on each, as the grouped
  aggregate's and the streamed joins' candidate slices do. Direct column
  inputs use the typed input scan, other checked integer inputs the row scan,
  as for directory ranges.
- **Partials and merge:** each chunk gets its own accumulators; chunks are
  merged in chunk order, which is ascending row-ID order, as directory ranges
  are merged in range order. A worker takes chunks from a shared queue.
- **Failures:** a worker stops at its first error or at the statement's
  cancellation between chunks. As before, a scan failure cancels and joins
  its peers and is reported rather than a peer's cancellation, and an input
  expression error replays the serial aggregate.
- **Pin:** the existing check of the statement's pin after a directory
  aggregate covers the candidate reads.

## Directory workers over the budget

When the coordinator attempted and got no candidates, the workers' directory
ranges carry the query `*` with the complete predicate: they no longer
discover the candidates themselves. A worker's budget is within every shared
budget in rows and key bytes (`TestFlexScanBudgetWithinSharedBudgets`, and
`flexSharedFor` is never below `flexSharedCandidates`), so its discovery of
the same complete set under the same pin would be refused too, or find no
plain index, or meet the same Search result limit. Before, each worker
counted the filter again: one more evaluation of the filter per worker (32
by default with Flex). A directory range with its full predicate is the
authoritative read either way, so this changes only how many Search queries
run.

## Diagnostics

On a Flex table, the `parallel_exact` plan reports `complete_flex_candidates`,
`candidate_chunks`, `candidate_window_counts` and
`candidate_windows_over_budget`, as `partitioned_exact` does, and
`exact_directory_ranges` is false when candidates were read. With candidates,
the coordinator records its plan again after the workers finish, because a
worker's typed input scan records a `typed_aggregate_inputs` plan of its own.
The worker tuning key distinguishes candidate reads. Non-Flex plans are
unchanged.

## Unchanged

- What a row source returns: every plan reads rows whose newest version and
  complete predicate decide the result.
- Candidate budgets, the windowed proof, the complete count and fetch and
  their checks, grouped aggregates, the serial aggregate, RAM databases, and
  tables of fewer than 2,048 row IDs (serial).
