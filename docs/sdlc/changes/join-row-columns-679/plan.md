# Plan

2026-12-08; base `b3157cec` (main); issue
[#679](https://github.com/redis/redis-adbc-driver/issues/679). See [intent](intent.md),
[spec](spec.md), [validation](validation.md).

## Done

1. Profile subset TPC-H Q9 on main on the dedicated EC2 Flex host and locate the remaining
   bytes ([intent](intent.md#problem)).
2. Add column-typed retained rows and canonical join keys (`go/join_dim_rows.go`), and move
   every `buckets` consumer to them:
   - `streamJoinPages`'s retention, spill hand-over and serial probe;
   - `starRowProbe`;
   - sideways filters and cross-key reductions (`go/join_snowflake.go`);
   - fact key demand (`go/star_fact_demand.go`);
   - the spilled partitions (`go/join_spill.go`).
3. Add transient scan rows: `scanRequest.rowPool`, `scanIter.usePool`, `recycle`, `rowMap`,
   and the `keep`/`keepReplies` lending. Set it from `scanItemWhere`.
4. Make the parallel dimension reader collect each chunk into a column store
   (`parallelTableRead`), with one row pool per worker.
   - The first build kept a free list per scan iterator. The Q9 profile showed no reuse,
     because each Flex candidate chunk is one 256-row page. The pool now spans a worker's
     scans of one table and column set.
5. Tests:
   - `go/join_dim_rows_test.go`: exact values, keys against `starRowKey`, drop and relink,
     cross-type lookups, allocation per retained row, and probe equivalence with the string
     buckets;
   - `go/scan_transient_rows_test.go`: transient pages against fresh pages, map reuse, ordinary
     scans staying fresh, page allocation, and a pool across scans;
   - the existing probe, demand and outer-join tests, through
     `starDimRowsFromBuckets`.
6. `gofmt`, `go vet`, the unit-only pass, the Q9 ABBA profiles with DuckDB validation, and the
   integration selection on a Redis Software 4x QPF fixture ([validation](validation.md)).

## Remaining

- Fact and output rows stay maps. Copying dimension columns into each output map
  (`colStore.copyRow`) and the owned fact maps' own decode are now the largest join-side
  allocations. Removing them needs a non-map row type for the derived-table consumers
  (`scanMem`, `evalItems`, `memTable`).
- go-redis reply parsing and HMGET command construction (`NewSliceCmd`,
  `queueHashFetchCommands`, `readSlice`) are about a fifth of Q9's bytes and are not row
  representation work.
- SF1 and multi-shard Flex runs were not made. Latency at SF1 is reply-wait bound.
