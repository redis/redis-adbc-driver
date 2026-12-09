# Specification

2026-12-08; base `786ad064` (main); issue
[#679](https://github.com/redis/redis-adbc-driver/issues/679). See [intent](intent.md),
[plan](plan.md), [validation](validation.md).

## Choice

Both inputs reach the same consumer, `serialDriverAggregate`. For each row it evaluates the
group key and the aggregates' arguments, adds the values to its accumulators, and, for a new
group, keeps the entries its representative reads after reduction
(`aggregateRepresentativeNeed`). It keeps nothing else of the row. So, as #908 did for a
select list, the rows can be lent to it in one scratch map that the next row overwrites.
Overwriting an existing key of a Go map allocates nothing.

For the derived table's rows, three options were weighed:

- **Build the maps later, only for readers that need them:** chosen. `memTable`'s callers
  that hand over fresh rows (`retainedMemTable`: derived tables, WITH queries, views and
  `VALUES`) now keep the rows by position (`memPositional`). A reader that needs maps gets
  them through `tableMeta.memRows`, built once, exactly as `memTable` built them. The
  aggregate reads the positional rows through a scratch map and never builds them.
- **Positional rows for every reader:** not chosen. Every reader of `tableMeta.mem` (scans,
  joins, semi-joins, recursive and DML CTEs, partitions) would change, for no gain where the
  maps are read more than once.
- **Drop the rows after the aggregate reads them:** not chosen. A relation can be read again
  (a WITH query referenced twice), and releasing it early would need reference tracking.

For the join's rows, the streamed join's sink (`starRowSink`, from #908) already writes each
output row into a scratch map. The aggregate's row function is handed to it as the sink.

## Contract

Results, row order, NULLs, value types, error statuses and messages, error precedence,
residual semantics, cancellation checks, cursor cleanup and Arrow ownership are unchanged.

1. **Held rows** (`go/mem_rows.go`).
   - `heldMemTable` holds the rows and the names `memTable` puts them under. The names are
     the columns' names after `nameColumns`, so names shared by several columns stay
     distinct. The caller must neither keep nor change the rows.
   - `memRows` builds the maps on its first call (`memRowMaps`, `memTable`'s loop) and drops
     the positional rows. Every later reader shares those maps. A mutex makes the build safe
     for concurrent readers.
   - `memLen` counts the rows without building maps. `setMem` replaces the rows with maps, as
     an assignment to `tableMeta.mem` did.
   - `renameColumns` renames held rows by their names alone, sharing the rows. Rows already
     built as maps are copied and renamed, as before.
2. **Eligibility** (`transientAggregate`, `go/aggregate_transient_rows.go`). The aggregate
   reads transient rows only when all of these hold; otherwise it reads `scanPages` as
   before:
   - no GPU execution was requested, the scan's WHERE is not `none`, and the scan reads an
     in-memory relation;
   - **a streamed join:** `streamingStarAggregate` already admitted the aggregate
     (`req.streamJoin`) and the relation is a join. Its order-insensitive reduction rules are
     unchanged.
   - **held rows:** the relation is still held by position and has no group, source keys,
     lazy source, view or join; the scan's residual WHERE reads only the current row
     (`rowLocalExpr`); and no group key or aggregate call holds a subquery.
3. **Streamed join** (`transientJoinAggregate`). It runs `streamJoin` with the scan's need,
   its residual and the aggregate's row function as the sink, as `scanStarJoinPages` runs it
   with a page visitor. A shape that declines does so before any row, where
   `scanStarJoinPages` would decline. `req.streamJoin` is then cleared, so `scanPages` goes on
   to `scanMem` and its snowflake attempt without trying the declined star again.
4. **Error precedence of the sink** (`go/join_stream.go`).
   - The serial probe hands rows to the sink one at a time. A page visitor saw them only
     when a page of `starOutputPage` (256) rows was full, or at the end. So the sink's first
     error is recorded, the rest of that page is still probed, and the error takes effect
     where the page's visitor error would have: at the page's end or at the final flush. A
     probe or residual error in the rest of the page still comes first.
   - The sink is not called again after its first error.
   - A parallel batch is one page that was produced in full before it is consumed, so a
     sink error there stops at once (#908).
5. **Held rows' evaluation** (`transientMemRows`).
   - Each row is written into one scratch map (`scratchMemRow`), which then holds exactly the
     entries `memRowMaps` would give that row.
   - `scanMem` checks the residual on every row, in order, before the aggregate sees any. So
     the residual's first error (`invalidArg`) and any cancellation seen while checking it
     come before an aggregate error. After the aggregate fails, later rows are still checked
     against the residual, and the aggregate's error is returned only when none fails.
   - Without a residual, the aggregate's first error is returned at once, as from the page.
6. **The aggregate** (`serialDriverAggregate`, `go/query.go`). The page loop's body is now a
   row function used by both paths. For a transient row, a new group's representative is a
   new map of the row's needed entries (`aggregateRepresentativeCopy`), since the row is
   valid only during the call. Accumulators keep evaluated values, never the row.
7. **Diagnostics.** A streamed join with a sink already records `transient_rows: true` in its
   plan (#908), so an aggregate over a streamed join now reports it. Held rows add no plan
   field.

## Boundaries

Changed:

- `go/mem_rows.go` (new): `memPositional`, `memRows`, `memLen`, `setMem`, `scratchMemRow`;
- `go/aggregate_transient_rows.go` (new): `transientAggregate` and its two inputs;
- `go/query.go` (`serialDriverAggregate`'s row function and the transient attempt; `scanMem`
  and the recursive path read `memRows`);
- `go/join_stream.go` (the serial probe's sink error at its page's end);
- `go/bind.go` (`heldMemTable`, `memTableColumns`, `memNames`) and
  `go/partition_retained_execution.go` (`retainedMemTable` holds its rows);
- `go/store.go` (`tableMeta.memPos`);
- every other reader or writer of `tableMeta.mem`, through `memRows`, `memLen` or `setMem`:
  `deferred_union_stream.go`, `dml_cte.go`, `grouping.go`, `join.go`,
  `join_order_diagnostics.go`, `join_snowflake.go`, `lateral.go`,
  `memory_alias_prefilter.go`, `partition_retained_capture.go`, `recursive.go`,
  `semijoin.go`, `snapshot_partitions.go`.

## Risks

- **A reader of `tableMeta.mem` that missed the conversion would see no rows.** Every
  reference in the package, tests included, now goes through `memRows`, `memLen` or
  `setMem`; the unit-only pass covers the readers that tests construct directly.
  `TestHeldMemTableMatchesMemTable` compares held and built relations, including a NUL byte
  in a value, shared column names, a copy changed through `setMem` and concurrent readers.
  `TestHeldMemTableRename` covers renamed relations sharing rows.
- **A stale entry in the scratch map would leak into the next row.** `scratchMemRow` writes
  every name of the row; rows are always as wide as their names. The held-row comparisons
  include NULLs and rows of mixed types.
- **An aggregate that keeps the row would change.** Accumulators keep evaluated values, and a
  representative is copied. `TestTransientAggregateMatchesMapPages` compares the transient
  and map-page paths for joins (Q3, Q5, an outer join, a star, unordered groups, HAVING and
  CASE), other inputs (COALESCE, aliases, a WITH query read twice and joined) and held rows
  (Q7, Q9, Q9 by month, unordered, a residual, a scalar aggregate, expressions, NULLs, a shared
  name, a WITH query). Each join case must report `transient_rows`, and each held case must
  leave its rows held by position.
- **Errors could change precedence.** `TestTransientMemAggregateErrorPrecedence` compares
  error text and SQLSTATE with the map pages for a residual error on a later row than the
  aggregate's, aggregate and group-key errors with and without a residual, and a residual
  error alone. `TestStreamJoinSinkErrorAtPageEnd` removes a spilled join's directory in the
  sink's first call, so the join fails before that row's page ends, and requires the join's
  I/O error rather than the sink's; without the removal, the sink's error is returned.
- **A non-local expression would be evaluated on a row it should not see.**
  `TestTransientMemAggregateRefusals` covers a subquery in an aggregate, in a group key and in
  the residual, and a volatile residual.
- **Allocation could still grow with the rows.** `TestTransientMemRowsAllocations` requires
  the same allocation count for 64 and 4,096 held rows.

## Acceptance

- Subset TPC-H Q9 on Redis Software Flex (4x QPF, managed tables): lower allocation and a
  lower GC share than main, measured before and after in ABBA order, with every result
  validated against DuckDB.
- `gofmt -l .`, `go vet ./...` and the unit-only pass are clean.
- The default Software integration and snapshot suites pass on Redis Software 4x QPF
  fixtures.
