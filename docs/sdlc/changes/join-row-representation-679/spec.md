# Specification

2026-12-07; base `a074a9ad` (main); issue
[#679](https://github.com/redis/redis-adbc-driver/issues/679). See [intent](intent.md),
[plan](plan.md), [validation](validation.md).

## Measured layout (Go 1.27.4, darwin/arm64, no Redis)

A scratch benchmark (not committed) built `map[string]V` with string keys, sized with `make`
to the entry count:

| value size | 3 entries | 8 entries | 9 entries | 17 entries (hint 18) |
|---|---:|---:|---:|---:|
| 152 B (`Value` on main) | 736 B / 5 allocs | 1536 B / 10 | 1944 B / 13 | 3704 B / 21 |
| 144 B (`Value` here) | 688 B / 5 | 1408 B / 10 | 1800 B / 13 | 3432 B / 21 |
| 128 B (inline) | 1328 B / 2 | 1328 B / 2 | 2776 B / 4 | 4952 B / 4 |
| 72 B (inline) | 816 B / 2 | 816 B / 2 | 1624 B / 4 | 3160 B / 4 |

Values larger than 128 bytes are stored out of line: a 48-byte map header, a 208-byte group of
eight 24-byte slots, and one allocation of the value's size class per entry. Values of 128 bytes
or less are stored inline, so every map of up to eight entries holds all eight values. A smaller
`Value` therefore helps only below about 72 bytes, and only for rows of four or more columns.
That requires holding `ColType` by reference throughout the package.

## Contract

Results, NULLs, value types, error statuses and messages, residual semantics, diagnostics
counters, cancellation checks and Arrow ownership are unchanged.

1. **`Value` layout.** `Kind` is `int16`, and `ColType` packs `Kind`, `Fixed`, `Text` and
   `Length` into one word. `ColType` drops from 88 to 80 bytes and `Value` from 152 to 144,
   which keeps it out of line and saves one 16-byte size class per decoded entry. Field order is
   layout only. Metadata stores `ColType` through its own JSON encoding, with `Kind` as a name,
   so the stored format does not change.
   `TestValueLayout` pins both sizes and requires `Value` to stay above 128 bytes.
2. **Positional snapshot pages.** For snapshot directory and Search-candidate scans with an
   explicit field list, `scanIter.nextPage` reads each page as HMGET reply slices
   (`nextReplies`, using `fetchRowSlices`). These scans apply the same missing-row, row-identity
   and tombstone checks as `next`, with the same errors. `keepReplies` decodes each reply
   straight into the row map through a per-scan `hashReplyLayout`. This skips the per-row
   `aggRow`. Scans whose consumer `keep` handles differently still get `aggRow`s built from the
   same replies (`hashReplyRow`, shared with `fetchRowsChunk`). Those consumers are a
   projection, GPU predicate, tie sort, Substrait budget, or semi-join or scalar page probe. So
   does a layout that `decodeRowCapacity` reads differently: unmanaged, `KeyRows`, no leading
   `__rowid`, or a repeated field. Missing-column defaults share `missingValueFor` with
   `missingValue`.
3. **Rejected-row reuse.** When the residual rejects a row decoded on `keep`'s ordinary path,
   the row map is kept on the scan iterator (`rejected`). The next row is written into it.
   Every entry except `__rowid` is written for every row, and a row without `__rowid` deletes
   it. The map is never cleared, because clearing would free the out-of-line values. Rows on
   the page-probe path are never reused, because the probes saw them. Close and the prefetch
   worker copy drop the map.

## Boundaries

Changed: `go/types.go`, `go/defaults.go`, `go/query.go` (`decodeRowCapacity` split into
`decodeRowInto`, `scanIter` fields, `keep`, `nextPage`, `close`), `go/store.go`
(`fetchRowsChunk` uses `hashReplyRow`), `go/scan_prefetch.go`, and the new
`go/hash_reply_rows.go`. The query-builder and semi-join functions named as the Q9 Flex work's
(`orUnionTerms`, `unionQuery`, `probeSemiJoin`, `rowInTerm` and others) were not touched.

## Risks

- A malformed HMGET reply whose width differs from the request is now `StatusInternal`
  "unexpected HMGET row width" on the positional path, as on the existing projection path.
  The `aggRow` path reads the values it gets, and an empty reply panics there. Valid replies
  behave identically.
- Reusing a map that something else still holds would corrupt a kept row. Only `keep`'s
  ordinary loop stores a map in `rejected`, after the residual rejects it and before any other
  code has seen it. `TestKeepRepliesMatchesKeepAndOwnership` checks that kept rows stay
  unchanged after later pages.
- The positional decoder duplicates `decodeRowCapacity`'s decisions.
  `TestHashReplyLayoutMatchesMapDecode` compares both on 3000 random replies per need set, with
  NUL bytes, invalid values, missing markers and reused maps.

## Acceptance

- `BenchmarkJoinRowDecode` (one op is one decoded row): lower bytes and allocations per row for
  every shape, against the same benchmark on `a074a9ad` ([validation](validation.md)).
- `gofmt -l .`, `go vet ./...` and the unit-only pass are clean.
- Pending, by the parent session: subset Q9 on Redis Software Flex with CPU and allocation
  profiles, GC share, and every result validated against DuckDB.
