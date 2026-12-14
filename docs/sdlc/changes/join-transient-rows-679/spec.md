# Specification

2026-12-08; base `6ae1cd0a` (main); issue
[#679](https://github.com/redis/redis-adbc-driver/issues/679). See [intent](intent.md),
[plan](plan.md), [validation](validation.md).

## Choice

The fact rows and output rows were left as maps because their consumers (`scanMem`,
`evalItems`, `memTable`, the aggregates) read rows by name through `map[string]Value`. Three
options were weighed:

- **A non-map row type for every consumer:** not chosen. Every evaluator, aggregate and
  `memTable` path would change, for rows that most consumers read only once.
- **Positional output rows (`[]Value`) handed to the consumers:** not chosen. Each row would
  still allocate 144 bytes per value. Every consumer would also need a column index in place
  of map lookups.
- **Transient output rows:** chosen. A select list that reads only the current row keeps
  nothing of that row but the values it computes. So the join can lend it one map, rewritten
  in place for every row. Overwriting an existing key of a Go map allocates nothing, so a row
  costs no map and no entry allocation. Its consumer, the evaluator, is unchanged.

The parallel fact workers cannot write into the coordinator's map, and the coordinator must
see the rows in the materialized join's order. So the workers send batches. A batch holds
each fact's values once, in a reused `colStore`, which keeps integer, date and time columns
pointer-free. Each output row is then its fact's number and its dimension rows' numbers.

## Contract

Results, row order, NULLs, value types, error statuses and messages, error precedence,
residual semantics, cancellation checks, cursor cleanup and Arrow ownership are unchanged.

1. **Eligibility** (`streamedJoinSelect`, `go/join_transient_rows.go`). `selectScanned`
   streams only when all of these hold:
   - Its scan reads a join's in-memory relation alone (`scanMem`'s join source). The scan has
     no group, source keys, lazy source or view, and its WHERE is not `none`.
   - There is no window, ORDER BY, LIMIT or OFFSET (including the expression forms), no
     set-returning item and no late projection.
   - A GPU execution was not requested.
   - Every select item and the scan's residual WHERE read only the current row: no
     subquery, window function, aggregate, volatile function, outer column reference or
     outer row reference (`rowLocalExpr`).
   - The join streams. `streamJoin` declines exactly where `streamJoinPages` declines: an
     eager shape, a fallback before any row, or a retained-allocation context. Then
     `selectScanned` continues as before.
2. **Evaluation** (`selectStreamedJoin`).
   - Each joined row is checked against the scan's residual WHERE, then the select list
     (`evalExpandedItems`) is evaluated, in the join's order.
   - The join's own error comes first, then the residual's first error in row order (as
     `scanMem` returns it, `invalidArg`), then the select list's first error (as
     `selectRows` returns it). The materialized path evaluates the whole join, then the
     residual over every row, then the select list. So after a select-list error, later rows
     are still checked against the residual. After a residual error, no row is evaluated
     further. In both cases the join runs to its end, so that a later join error still wins.
   - The output is the same `[][]Value` that `selectRows` returns.
3. **Scratch rows** (`starScratch`).
   - The sink's map has a positional layout: the fact's columns, then each dimension
     store's columns. A row writes its present entries in place and deletes the ones it
     lacks, so the map holds exactly the row's entries: a missing fact column, a
     dimension row without a column and an outer miss included.
   - When the layout has a name twice (a dimension column with a fact column's name), each
     row is written into the cleared map, fact first, then each dimension in order. The last
     writer wins, as in `mergeDimRow`.
   - A fact with an entry outside the layout, a new dimension store (a spilled join's next
     partition) or a store with new columns rebuilds the layout.
   - The map is valid only while the sink runs. The sink changes nothing in it and keeps
     nothing that refers to it.
4. **Serial probe** (`streamJoin`).
   - With a sink, the probe records each dimension's selected row (or `outerMiss`) instead
     of merging it into a new map.
   - At a leaf, it writes the scratch row, checks the shape's residual on it, and hands the
     row to the sink.
   - The spilled join runs the same probe for each partition.
5. **Parallel fact workers** (`parallelStarJoinChunksMode`, `scanParallelStarFacts`,
   `scanParallelStarCandidates`).
   - With a sink, the facts are not owned. Each worker has its own row pool
     (`transientFactPools`), which its chunk scans share, as #902's dimension readers do.
     The chunk policy is unchanged (`starChunkRows`).
   - A worker walks each fact's dimension combinations in `walk`'s order, with the same
     cancellation checks (`walkSel`). It checks the shape's residual on its own scratch row,
     then appends the output row to its batch.
   - A batch holds up to `starOutputPage` (256) output rows. Each fact's values are stored
     once, column by column, through `colStore.add`: typed storage only for values that rebuild
     identically, plain `Value`s otherwise. A column first seen mid-batch reads as absent
     for the earlier facts.
   - The coordinator consumes the batches in chunk order through one scratch row. It then
     returns each batch to one free list that all workers share. The list has room for
     every batch made (at most two per worker, plus the one being consumed). A reused batch
     keeps its columns and storage (`colStore.truncate`).
   - Once the consumer stops (`stop`), workers drop their batches. An error drops a chunk's
     unsent rows, as the map pages do.
6. **Diagnostics.** A streamed join with a sink records `transient_rows: true` in its plan:
   the serial and snowflake plans, and both parallel fact readers'.

## Boundaries

Changed:

- `go/join_transient_rows.go` (new): the sink, scratch rows, batches, the worker walk and
  `selectStreamedJoin`;
- `go/join_stream.go` (`starShape.sink`, `streamJoin`, the serial probe);
- `go/join_star_chunks.go` (batch events, free list, consumption);
- `go/join_stream_parallel.go` and `go/join_star_candidates.go` (unowned facts, pools,
  marker);
- `go/join_dim_rows.go` (`colStore.truncate`);
- `go/query.go` (`selectScanned` tries `selectStreamedJoin` first).

`go/store.go`, `go/flex_key_tags.go` and `go/snapshot_candidates.go` were not touched; #677's
work owns them.

## Risks

- **A select list that reads other rows or depends on evaluation order would change.**
  `rowLocalExpr` excludes subqueries, windows, aggregates, volatile functions and outer
  references. `TestStreamedJoinSelectRefusesNonLocalExpressions` covers each exclusion, and
  ORDER BY, LIMIT and set-returning items.
- **A stale entry in the scratch map would leak into the next row.**
  `TestStarScratchMatchesMergedRows` compares every row, through the map and through
  batches, with `mergeDimRow`'s rows: missing fact columns, a new fact column mid-batch, a
  decimal then a string in one column, dimension rows without a column, outer misses and
  overlapping names. A second pass refills recycled batches in another order.
  `TestStarScratchStoreChangeAndSinkError` covers a replaced dimension store.
- **A recycled batch or pooled map still in use would change a row.** A sent batch is not
  written until it comes back through the free list. A pooled fact map is read only while
  its page is processed, and batches copy its values. Decoding writes new `Value`s and never
  changes a decoded decimal. `TestTransientParallelChunksMatchMapPages` checks ordered
  equality with the map pages over three workers, nine chunks and reused fact maps.
- **Errors could change precedence.** `TestSelectStreamedJoinErrorPrecedence` compares
  residual and select-list errors with the materialized path.
- **Results or order could differ.** `TestSelectStreamedJoinMatchesMaterialized` compares
  the streamed and materialized select lists for inner, outer, computed and Q7- and Q9-shaped
  queries. On Redis, `TestSQLSnowflakeJoinsManaged` compares the eager join, the streamed join
  and the streamed join materialized before its select list. It asserts that q7 uses
  transient rows.

## Acceptance

- Subset TPC-H Q9 on Redis Software Flex (4x QPF, managed tables): lower allocation and a
  lower GC share than main, measured before and after in ABBA order, with every result
  validated against DuckDB.
- `gofmt -l .`, `go vet ./...` and the unit-only pass are clean.
- The affected integration and snapshot selections pass on a Redis Software 4x QPF fixture.
