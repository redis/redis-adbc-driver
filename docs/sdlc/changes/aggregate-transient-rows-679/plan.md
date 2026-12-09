# Plan

2026-12-08; base `786ad064` (main); issue
[#679](https://github.com/redis/redis-adbc-driver/issues/679). See [intent](intent.md),
[spec](spec.md), [validation](validation.md).

## Done

1. Take the two items #908's record left
   ([plan](../join-transient-rows-679/plan.md#remaining)): the derived table's result maps
   (`memTable`) and the map pages an aggregate over a streamed join receives.
2. Hold in-memory relations by position until a reader needs maps (`go/mem_rows.go`):
   `memPositional`, built once on demand (`memRows`), counted without building (`memLen`),
   replaced through `setMem`, renamed by names alone. `retainedMemTable` holds its rows
   (`heldMemTable`, `go/bind.go`). Every reader and writer of `tableMeta.mem` goes through
   these.
3. Hand both inputs to the aggregate as transient rows (`go/aggregate_transient_rows.go`,
   `go/query.go`):
   - the aggregate's page loop becomes a row function, with a copied representative for a
     transient row;
   - a streamed join runs `streamJoin` with that row function as its sink;
   - held rows are read through one scratch map, with `scanMem`'s residual and error order.
4. Defer the serial probe's sink error to the end of its page, where a page visitor's error
   took effect (`go/join_stream.go`).
5. Tests (`go/aggregate_transient_rows_test.go`; on Redis, `TestSQLSnowflakeJoinsManaged`
   requires transient rows for q3, q5 and q7 and compares their rows with the eager join and
   with the streamed join read as map pages):
   held against built relations, renaming, allocation per row, the transient against the
   map-page aggregate, error precedence, refusals, and the sink's error at a page's end.
   Mutation checks: reporting the sink's error at once, returning the aggregate's error
   before later residual errors, and removing the refusals each fail a test.
6. `gofmt`, `go vet`, the unit-only pass, Q9, Q5 and Q3 profiles in ABBA order on Redis
   Software Flex, the release harness with DuckDB validation, and the default Software,
   snapshot and Flex REDIS_URI suites ([validation](validation.md)).

## Remaining

- A relation renamed by a column alias list (`AS x(a, b)`, TPC-H Q13) is read as a one-item
  join, and its rows are still copied into maps.
- Other readers of a held relation (select lists, set operations, windows, joins) build its
  maps once, as before.
- go-redis reply parsing, HMGET command construction and `snapshotKeyPair` are not row
  representation work and stay outside #679 ([#908's record](../join-transient-rows-679/plan.md#remaining)).
- SF1 and multi-shard Flex runs were not made. Latency at SF1 is reply-wait bound.
