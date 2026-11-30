# Spec

2026-11-29; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## `flexSharedFor(m)`

The shared budget of a parallel reader of table `m`:
- `flexSharedCandidates` (524,288 rows, 64 MiB of key bytes) when:
  - `m`'s row count (`starRows`: the sum of its snapshot segments' rows) is unknown;
  - or half of it is at most `flexSharedCandidates`' rows;
  - or `flexSharedCandidatesMax` is no larger than `flexSharedCandidates`.
- Otherwise `min(rows/2, 1,000,000)` rows, and key bytes in the same proportion as `flexSharedCandidatesMax`: 128,000,000 bytes for 1,000,000 rows. It is never below `flexSharedCandidates`' bytes.

`flexSharedCandidatesMax` is 1,000,000 rows, Search's default `search-max-search-results`. A Search with a lower limit refuses the fetch, and the reader falls back as before: `errCompleteSnapshotLimit`, then a count, and the directory when over.

Tables of up to 1,048,576 rows keep 524,288. At TPC-DS SF1:

| Table | Rows | Budget |
|---|---:|---:|
| `catalog_sales` | 1,441,548 | 720,774 |
| `store_sales` | 2,880,404 | 1,000,000 |
| `inventory` | 11,745,000 | 1,000,000 |

## Where it applies

- **Streamed joins:** `flexReaderPlan`'s complete fetch and its refusal check, and `sharedFlexCandidates`, use `flexSharedFor(view)` for the reader's table.
- **Partitioned aggregates:** `flexAggregateCandidates` uses `flexSharedFor(meta)` for its count check and its fetch.
- **Unchanged:**
  - Every reader still checks the complete predicate on each candidate row, with the same visibility and pin checks.
  - `flexScanCandidates`, the single-scan budget, also used for `over` in `flexReaderPlan`.
  - `flexFactDemandLimit`'s budget estimate, which keeps `flexSharedCandidates`.

## Tests

Tests that shrink `flexSharedCandidates` to force the directory path shrink `flexSharedCandidatesMax` with it.

## Not covered

- **Filters keeping more than half of a large table** read the directory, as before.
- **Search's result limit:** a site that configures a different `search-max-search-results` gets no larger budget from it.
