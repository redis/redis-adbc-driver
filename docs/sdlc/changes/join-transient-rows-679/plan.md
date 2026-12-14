# Plan

2026-12-08; base `6ae1cd0a` (main); issue
[#679](https://github.com/redis/redis-adbc-driver/issues/679). See [intent](intent.md),
[spec](spec.md), [validation](validation.md).

## Done

1. Profile subset TPC-H Q9 on main on a dedicated EC2 Flex host, and locate the join-side
   bytes that #902 left: output-map copies and fact-map decoding ([intent](intent.md#problem)).
2. Add transient join rows (`go/join_transient_rows.go`):
   - the sink and its scratch map, with in-place layout and overlap handling;
   - `streamJoin`, a sink for the serial probe and the spilled join (`go/join_stream.go`);
   - `selectStreamedJoin`, its eligibility check, and the call from `selectScanned`
     (`go/query.go`).
3. Make the parallel fact readers send batches to a sink (`go/join_star_chunks.go`,
   `go/join_stream_parallel.go`, `go/join_star_candidates.go`). The facts are decoded into
   one row pool per worker.
   - The first build sent each fact's values as `[]Value` with a free list per worker. It
     cut allocation by about 12%.
   - Sharing one free list among the workers changed nothing measurable, because nearly
     every batch was in flight at once.
   - Holding the batch's facts in a reused `colStore` (`colStore.truncate`) removed that
     allocation.
4. Record `transient_rows` in the join plans, and keep it in the release harness's plan
   allowlist (`benchmarks/olap-release/diagnostics.py`).
5. Tests:
   - `go/join_transient_rows_test.go`: scratch rows and batches against `mergeDimRow`,
     recycled batches, store changes, sink errors, allocation per row, the parallel chunks
     against the map pages, streamed against materialized select lists, error precedence and
     the eligibility exclusions;
   - `TestSQLSnowflakeJoinsManaged`: transient rows on Redis, against the eager join and the
     streamed join materialized first;
   - `test_diagnostics.py`: the allowlisted plan field.
6. `gofmt`, `go vet`, the unit-only pass, the Q9 ABBA profiles with DuckDB validation, and
   the integration and snapshot selections on a Redis Software 4x QPF fixture
   ([validation](validation.md)).

## Remaining

- The derived table's result rows still become one map each (`memTable`) for the outer
  query. In Q9 that is about 4% of the bytes, the next join-side item.
- Aggregates over a streamed join at the same level (the Q3 and Q5 shapes) still receive map
  pages. A transient aggregate input would need the same row-local checks for the
  aggregates' arguments and filters.
- go-redis reply parsing (`readSlice`, about 16% of this change's Q9 bytes), HMGET command
  construction (`queueHashFetchCommands` with `NewSliceCmd`, about 17%) and `snapshotKeyPair`
  (about 6%) are now about two fifths. They are not row representation work.
- SF1 and multi-shard Flex runs were not made. Latency at SF1 is reply-wait bound.
