# Specification

2026-12-08; base `b3157cec` (main); issue
[#679](https://github.com/redis/redis-adbc-driver/issues/679). See [intent](intent.md),
[plan](plan.md), [validation](validation.md).

## Choice

The issue lists three options. This change uses column-typed storage for the rows a streamed
join retains, and keeps maps at every boundary where rows leave the join:

- **Column-typed retained dimension rows:** chosen. The retained rows are the long-lived part
  of the heap while the fact streams, so they set how much the collector marks on each cycle.
  An integer or date column becomes one `[]int64`, which holds no pointers.
- **Positional `[]Value` rows with a shared column index:** not chosen for the retained rows.
  A `[]Value` row is still 144 bytes per value, and each value holds pointers (`ColType`'s
  strings and record type, the string payload, the decimal). It would remove the map
  overhead but not the marked bytes.
- **`ColType` by reference:** not chosen. #889 measured that a `Value` of 72 bytes or less
  helps only rows of four or more columns, and the change touches every `.T` use in the
  package.

Fact rows and output rows stay maps. Their consumers (`scanMem`, `evalItems`, `memTable`, the
aggregates and the Arrow builder) take maps, and the owned-fact path already extends each fact
map in place.

## Contract

Results, NULLs, value types, error statuses and messages, row order within a key, residual
semantics, diagnostics, cancellation checks, cursor cleanup and Arrow ownership are unchanged.

1. **Retained dimension rows** (`go/join_dim_rows.go`).
   - `starDimension.buckets` (`map[string][]map[string]Value`) becomes `rows *starDimRows`.
   - A `colStore` holds rows column by column. A column is created when a row first brings it;
     earlier rows read as lacking it.
   - A column picks typed storage from its first value's kind:
     - `[]int64` for integers, bool, date, time and timestamp;
     - `[]float64` for floats;
     - `[]string` for strings and binary;
     - `[]*big.Int` for decimals.
   - A value goes into typed storage only if rebuilding it from the column's `ColType`, its
     NULL flag and the one payload field gives back the identical `Value` (`==`). Anything
     else turns the whole column into `[]Value`, keeping its earlier rows exactly. This covers
     a second type, an interval, a timetz, an extra payload field and a NaN.
   - NULL and missing columns are bitsets that are allocated only when a row needs one.
   - Reading a row returns exactly the values that were added, with their columns. Rows are
     limited to the shape's output columns (`outNeed`), as `compactDimensionRow` did.
2. **Keys** (`starKey`).
   - A key is held as one or two `int64`s when each key column's `joinKey` is
     `"n"+FormatInt(i)` for some `int64` i. This covers integer and bool columns, integral
     decimals, and integral floats below 1e15.
   - Any other key is its full `starRowKey` string.
   - The integer form is a function of the `starRowKey` string, and `text()` rebuilds that
     string. So two keys are equal exactly when their `starRowKey` strings are equal, whatever
     types the fact and dimension columns have.
   - Integer and bool fact values take the integer form without building a string.
   - Each key's rows are a chain in insertion order, the order of the former bucket slice.
3. **Consumers.**
   - The serial probe and `starRowProbe` (`lookup`, `walk`, `ownedRow`) read dimension rows
     through the chains and copy their columns into the output maps. They keep the merge
     order, last-writer rules and outer-miss handling.
   - Sideways filters, cross-key reductions and fact key demand read typed values back as
     `Value`s and apply the same checks.
   - A cross-key reduction marks dropped rows dead and relinks their chains. A key left
     without rows is removed, as an emptied bucket was deleted.
   - A spilled dimension writes each held row with its key's `starRowKey` string.
     `loadDim` parses the written key back into the same canonical form.
4. **Transient scan rows** (`scanRequest.rowPool`, `scanRowPool`).
   - A row pool holds row maps that a consumer of transient pages is done with. It belongs
     to one goroutine and serves scans of one table and one set of decoded columns: the
     first scan to use it records them, and a later scan of another table or column set
     reads fresh rows (`scanIter.usePool`).
   - Only `scanPages`'s own cursor loop honors the pool. It clears `rowPool` before every
     other path: in-memory relations, key lookups, streamed joins and unions, and scans
     beyond the cap. The scan must also be eligible: not on the page-probe, projection,
     tie-sort, GPU, late-materialization, live, unmanaged or ordered paths
     (`transientEligible`).
   - On `keep`'s and `keepReplies`' ordinary decode, the row maps lent with one page return
     to the pool when the next page is asked for, or when the scan closes, and `rowMap`
     decodes into them again. A map is reused only for rows with the same entries. Every
     entry except `__rowid` is written for every row, and a row without `__rowid` deletes
     it.
   - Each Flex candidate chunk is a single 256-row page with its own scan, so a pool that
     lived only within one scan would never reuse a map. The pool therefore spans a
     worker's scans.
   - The streamed join's `scanItemWhere` gives its scan a pool. Its consumers each copy
     what they keep and change nothing: the dimension store, the date guards, the serial
     probe's merges and the spill files.
5. **Parallel dimension reads** (`parallelTableRead`).
   - Each worker of the parallel dimension reader has its own row pool, used by all of its
     chunk scans.
   - Each worker copies its chunk's rows, limited to the shape's output columns (which
     include the key columns), into a per-chunk `colStore`.
   - The coordinator receives the stores in chunk order. Under the cap it appends each store
     whole, checking cancellation every 256 rows. If spilling or the cap applies, it builds
     maps of the store's rows and passes them through the unchanged row-by-row path.
   - `parallelTableRows`, the eager join's caller, is unchanged.

## Boundaries

Changed:

- `go/join_dim_rows.go` (new);
- `go/join_stream.go`, `go/join_star_probe.go`, `go/join_snowflake.go`, `go/join_spill.go`,
  `go/star_fact_demand.go`;
- `go/query.go` (`scanRequest`, `scanRowPool`, `scanIter`, `usePool`, `recycle`, `keep`,
  `next`, `close`), `go/hash_reply_rows.go` (`rowMap`, `keepReplies`) and
  `go/aggregate_scan.go` (`scanPages`).

`go/store.go`, `go/flex_key_tags.go` and `go/snapshot_candidates.go` were not touched; #677's
work owns them. `go/flex_key_tags_test.go` changed one fixture line, from `buckets:` to
`rows:`.

## Risks

- **A reused row map that something still holds would change a kept row.** Only
  `scanItemWhere` and `parallelTableRead` set a row pool, and both callers copy. `scanPages`
  clears it everywhere else, and a pool serves only its first scan's table and columns.
  `TestTransientScanRowsMatchFreshAndReuseMaps` compares transient and fresh pages and
  checks that maps are reused.
  `TestScanRowsStayFreshUnlessTransient` checks that an ordinary scan never reuses a returned
  row. `TestScanRowPoolSpansScansOfOneLayout` checks that closing a scan returns its maps,
  that a second scan of the same layout reuses them, and that another column set, another
  table and a tie-sorted scan do not.
- **A typed column could change a value.** The `==` check stores only values that rebuild
  identically. `TestStarDimRowsReturnExactValues` covers NULLs, missing columns, a second type,
  an extra payload field, a NaN, negative zero, a NUL byte, an interval and `keep`'s column
  limit.
- **Canonical keys could join differently from string buckets.**
  `TestStarKeyMatchesStarRowKey` checks, for one-, two- and three-column keys over integer,
  bool, decimal, float, NaN, large, string, date and NULL values, that canonical keys are
  equal exactly when their `starRowKey` strings are, and that `text()` and `starKeyFromRowKey`
  rebuild them. `TestStarDimRowsLookupAcrossTypes` and `TestStarDimRowsProbeMatchesBuckets`
  compare lookups and probes with the string-bucket algorithm.

## Acceptance

- Subset TPC-H Q9 on Redis Software Flex (4x QPF, managed tables): lower allocation and a
  lower GC share than main, measured before and after in ABBA order, with every result
  validated against DuckDB.
- `gofmt -l .`, `go vet ./...` and the unit-only pass are clean.
- The integration suites pass on a Redis Software 4x QPF fixture.
