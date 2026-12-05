# Specification

2026-12-04; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Where it applies (`flexAggregateCandidates`, `go/partitioned_aggregate.go`)

A Flex partitioned aggregate with a Search filter chooses its row source
with the shared budget, `flexSharedFor` (up to half the table's rows, at most
1,000,000, with key bytes in proportion). Before the existing complete count
(`completeFlexCandidateCounts`), it calls `flexCandidatesOverBudget` with the
table's last row ID:
- **Proven over the budget:** the aggregate reads exact directories, as a
  refused complete count makes it do. No complete count is taken.
- **Otherwise,** including every outcome below that does not apply or is
  inconclusive, the complete count runs and decides, as before.

## Join readers (`flexReaderPlan`, `go/join_star_candidates.go`)

A parallel join reader (the streaming star and snowflake joins' fact and
large-dimension reads) fetches its filter's complete candidates, up to its
shared budget's keys, in one FT.SEARCH (`fetchCompleteFlexCandidates`), and
discards them when the set is over that budget. Before the fetch, it calls
`flexCandidatesOverBudget` with the same budget (`flexSharedSplitFor`) and the
table's row sequence:
- **Proven over the budget:** the reader reports `over` from the windows'
  lower bounds against the scan budget (`flexScanCandidates`, 131,072 rows),
  which is within every shared budget in rows and key bytes, so the shared
  refusal proves it. The reader reads exact-directory ranges, as a refused
  fetch makes it do, without the fetch.
- **Otherwise,** or when the row sequence cannot be read, the fetch runs and
  decides, as before. Key unions (`flexWindowUnion`) never use windows.
- **Later (2026-12-05):** a correlated subquery's streamed join skips the
  windows: they made TPC-H Q2, which runs its subquery's join for each of 460
  parts, 5 s slower ([record](../flex-correlated-window-counts/spec.md)).

## The proof (`flexCandidatesOverBudget`, `go/flex_window_counts.go`)

- **Windows.** Row IDs 1..last are split into `ceil(last / 65,536)` windows
  (`flexWindowRows`). Window `w` counts `(query) @__rowid:[lo hi]` with
  `FT.SEARCH … NOCONTENT LIMIT 0 0 TIMEOUT 0 DIALECT 2` on each source's index
  (the same sources as the complete count, `newSnapshotPageFilter`). The first
  window starts at `-inf` and the last ends at `+inf`, so every row ID is in
  exactly one window.
- **Why it is a proof.** A row has one row ID, so in each source the windows'
  counts sum to at most the query's count. `flexCandidateCounts.refused` is
  monotone in the counts: once the counts so far, as each source's count, are
  refused, the complete counts are too. Counts are never used as the
  complete count.
- **Order and concurrency.** Windows run 6 at a time (`flexUnionWorkers`),
  in bit-reversed order (`flexWindowOrder`), so each wave samples the whole
  row-ID range. For SF1 lineitem's 92 windows the first wave is 0, 64, 32, 16,
  80 and 48.
- **Stopping.** At the first of:
  - the proof (`over`);
  - after a wave (6 windows), the counts scaled to every window fit the
    budget, in rows and key bytes: the set may fit, so the caller counts it
    exactly. (A first draft required 3/4 of the budget; a set just under it,
    such as TPC-H Q3's orders at 97%, then counted every window before the
    exact fetch.)
  - a window whose reply has a warning or is not a count, or an error: the
    caller counts exactly, as before;
  - the statement's cancellation, which is returned;
  - the last window.
  Windows already running finish before it returns.
- **Not applied** (no windows counted): no plain Flex index (no
  `newSnapshotPageFilter`), fewer than 4 windows (`flexWindowMin`; tables of
  at most 196,608 row IDs), or a query that may hold a union (an unquoted,
  unescaped `|`), a `~`, or more than 4,096 bytes. Each union term costs
  milliseconds per evaluation with Flex, so windows would multiply it.

## Why a window needs no proofs of its own

A refusal only selects the exact-directory partitions, which resolve
visibility, newest versions and tombstones and check the complete predicate on
every row, as they do without a filter. A wrong window count could only choose
the slower source, never lose or add a row. The windows check no statement pin
of their own: the partitions validate it as they read.

## Diagnostics

The aggregate plan's execution diagnostics gain `candidate_window_counts`
(windows counted) and `candidate_windows_over_budget` (the proof). Every
execution reports `flex_window_counts` and `flex_window_refusals`, summed over
its readers. The OLAP harness keeps these fields in its public records.

## Unchanged

- The rows read and returned, visibility, the complete count's and fetch's
  own paths and checks, the candidate read when a set fits, RAM databases,
  and every reader other than the Flex partitioned aggregate and
  `flexReaderPlan`.
- The join order's own filter counts (`countMatches`) and serial candidate
  scans; see [plan](plan.md).
