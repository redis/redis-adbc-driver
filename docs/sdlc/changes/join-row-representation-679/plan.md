# Plan

2026-12-07; base `a074a9ad` (main); issue
[#679](https://github.com/redis/redis-adbc-driver/issues/679). See [intent](intent.md),
[spec](spec.md), [validation](validation.md).

## Done

1. Measure without Redis: `BenchmarkJoinRowDecode` (`go/join_row_decode_bench_test.go`) decodes
   prebuilt HMGET reply pages for Q9-like fact and dimension shapes, with and without residuals.
   A scratch map-size benchmark showed that `Value` entries are stored out of line, one
   allocation each.
2. Shrink `Value` to 144 bytes by reordering `ColType`, keeping it out of line
   (`go/types.go`, `TestValueLayout`).
3. Decode snapshot directory and candidate pages positionally (`go/hash_reply_rows.go`,
   `scanIter.nextPage`), with `aggRow` fallbacks for every other consumer.
4. Reuse residual-rejected row maps on `keep`'s ordinary path (`decodeRowInto`,
   `scanIter.rowMap`).
5. Tests in `go/hash_reply_rows_test.go`: decoder equivalence against `decodeRowCapacity`, layout
   declines, `keep` and `keepReplies` equivalence and row ownership, rejected-map reuse
   allocation bounds, the Substrait budget on the fallback, snapshot scan equivalence, and an
   end-to-end `openScan` that takes the positional path.
6. Re-run the benchmark against `a074a9ad`, then run `gofmt`, `go vet` and the unit-only pass
   ([validation](validation.md)).

## Remaining

1. Parent session: profile subset Q9 on Redis Software Flex (CPU, allocations, GC share)
   before and after, as in [join-reader-allocations](../join-reader-allocations/validation.md).
   Validate every result against DuckDB, and record the run in [validation](validation.md).
2. Run the snapshot and join integration selections against a disposable Software database.
   Only the unit-only pass ran here.
3. Larger representation changes, each measured separately:
   - positional or column-typed rows through `streamJoinPages`, `starRowProbe`, `mergeRows`,
     the dimension tables and the Arrow builder (the owned fact rows and join outputs are still
     maps);
   - positional decode for the FT.AGGREGATE cursor-page path, which needs its `fetchRowsChunk`
     metadata merge changed, and for `directKeys` fetches;
   - a `Value` of 72 bytes or less (`ColType` by reference), which helps rows of four or more
     columns but touches every `.T` use in the package;
   - the `big.Int` allocated for each decoded decimal.
4. Open a PR for #679 with this record and the Flex evidence. Not done here: this change was
   committed locally only.
