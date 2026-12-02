# Plan

2026-12-02; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

Files:
- `go/flex_union_batches.go` (new):
  - `flexUnionBatches` and `flexUnionAlts` split a key union;
  - `completeSnapshotSearch` runs the batches and merges their replies.
- `go/snapshot_flex_candidates.go`: the single complete-candidate Search call
  is renamed `completeSnapshotSearchOnce`. Its callers keep calling
  `completeSnapshotSearch`.
- `go/flex_union_batches_test.go` (new): splitting and batched-read
  equivalence against a fake index, with no Redis.
- `go/flex_union_batches_integration_test.go` (new): a Flex streamed join with
  a 1,000-key demand, through SQL.
- `docs/redis-flex-stopgap.md`: the key-union cost paragraph.

Order:
1. **Profile Q9's pieces on SF1 Flex** with a main-equivalent build. The
   part ⋈ lineitem join is the cost (see [intent](intent.md)).
2. **Time the union directly** on lineitem's index, read-only: as one query,
   as serial batches, and with 6 or 16 batches at a time.
3. **Split the union.** Write the splitting test, then `flexUnionBatches`.
   Check that the overlap case fails with the disjointness check removed.
4. **Batch the read.** Write the fake-index equivalence test and the SQL
   integration test, then `completeSnapshotSearch`. Confirm both fail with
   batching disabled.
5. **Run the checks:**
   - the new tests and the Flex candidate, star-join and snowflake suites,
     including `-race`;
   - the full package on the RAM test database;
   - the new tests on the Flex test database;
   - the unit-only pass, `gofmt` and `go vet`.
6. **Profile Q9 on SF1 Flex** with a library built from this tree, and its
   parent build.

Not done here:
- **Other large unions.** TAG unions, decimal keys and unions with exclusive
  or infinite bounds keep one query. So does a union under a top-level OR.
- **Choosing the batch count from the shard.** The 6 workers and 256 terms
  were measured on one 1-shard 4x QPF database, not read from it.
- **Q9 under 60 s with margin.** After this, Q9's remaining time is the
  orders and partsupp reads and the aggregate.
