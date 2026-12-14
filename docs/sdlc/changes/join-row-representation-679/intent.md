# Intent

2026-12-07; base `a074a9ad` (main). Requested through the work on
[#679](https://github.com/redis/redis-adbc-driver/issues/679), which follows
[join-reader-allocations](../join-reader-allocations/intent.md) (#652). Status: local change,
not pushed or released. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

## Problem

After #652, the subset TPC-H Q9 profile still attributed about 46% of the streaming
star/snowflake join readers' bytes to the per-row `map[string]Value` rows that
`decodeRowCapacity` builds, and about 12% more to the raw `aggRow` reply maps from
`fetchRowsChunk`. GC was still about 30% of CPU samples.

The issue models a decoded row at about 1.4 KB, assuming every row map is one inline 8-slot
group of 152-byte `Value`s. A benchmark without Redis showed that this is not how Go 1.27 stores
these maps. A map value larger than 128 bytes is stored out of line, one heap object per entry,
so a decoded row costs about 256 bytes plus the size class of `Value` per entry (160 bytes for
152-byte values). A two-column row costs about 600 bytes, not 1.4 KB. A `Value` of 128 bytes or
less is stored inline, and then every row map holds all eight slots. For rows of up to two
columns, that costs more than the current layout.

## Desired behavior

Lower the bytes and allocations per row read by the snapshot scans that feed the streaming join
readers. Keep results, NULLs, value types, errors, Arrow ownership, cancellation and cleanup
identical. Prefer a contained change to a rewrite of the row representation.

## Consumers

- Every reader that decodes managed-table rows through `scanIter.keep`, including the streaming
  star/snowflake join readers' fact and dimension scans.
- Snapshot exact-directory and Search-candidate pages (`snapshotDeltaScan`,
  `snapshotCandidateScan`) with an explicit field list.

## Exclusions

- Column-typed batches or positional `[]Value` rows through the join consumers (`mergeRows`,
  `streamJoinPages`, `starRowProbe`, dimension tables, the Arrow builder).
- A `Value` of 72 bytes or less (`ColType` by reference): it touches every `.T` use in the
  package.
- The FT.AGGREGATE cursor-page path and its metadata merge, the `directKeys` fetch path and
  unmanaged/KeyRows reads, which keep their `aggRow` decode.
- The SF1 latency gain. On SF1 Flex, workers spent most of their time waiting on replies
  ([tpch-flex-read-path](../tpch-flex-read-path/validation.md)).

## Unresolved

The subset Q9 profile on Redis Software Flex (CPU, allocations, GC share, results validated
against DuckDB) has not been run for this change. The parent session will run it on its EC2
Flex host. No review or acceptance decision has been recorded.
