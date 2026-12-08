# Validation

2026-12-07; base `a074a9ad` (main); issue
[#679](https://github.com/redis/redis-adbc-driver/issues/679). See [intent](intent.md),
[spec](spec.md), [plan](plan.md).

## TPC-H Q9 on Redis Software Flex

The issue's profile used the 10% TPC-H subset on RAM Software. Analytical work now targets
Flex, so this profile used TPC-H SF 0.1 on Flex instead. The absolute figures differ from the
issue's: here Q9 allocates 0.9 GB per execution, not 4.9 GB, and decoded row maps are about 30%
of its bytes, not 46%.

Environment:

- **Host:** a dedicated EC2 m7gd.4xlarge (arm64, Ubuntu 24.04, Docker 29.1.3) in us-west-2.
- **Server:** Redis Software 8.8.0, Flex v2 (`bigstore_version` 2, `search_on_bigstore`), 1
  shard, `noeviction`, 4x QPF active and verified at fixture setup, 6 Search workers. It is
  the same database as the #677 TPC-H measurements
  ([#886](https://github.com/redis/redis-adbc-driver/pull/886)).
- **Client:** 4 CPUs (`GOMAXPROCS=4`), in the server's Linux network namespace (TLS to
  localhost, no published port).
- **Data:** TPC-H SF 0.1 managed tables (`adbc.redis.flex=true`); both builds read the same
  tables.
- **Builds:** `make build` of `a074a9ad` (`v0.0.34-main.a074a9ad`, library sha256 `d3f9ef11…`)
  and of `ed5c5e31` (`v0.0.34-issue679.1`, `d77fbe5b…`). The harness metadata recorded the
  same digests.

**Release harness** (`benchmarks/olap-release`, `tpch --scale-factor 0.1 --reuse-loaded
--query 9`):

- Four fresh output folders in ABBA order: main, change, change, main. Each passed the Flex
  compaction gate (`--load-only --reuse-loaded`) before its query.
- Each folder ran one warm-up and three timed executions, and DuckDB validated all four.
- Allocation is `process_allocated_bytes_during_execute` from the warm-up's execution
  diagnostics.

**All 16 executions validated against DuckDB (175 rows).**

| | main `a074a9ad` | this change |
|---|---:|---:|
| allocated per execution | 915.9 / 916.0 MB | 784.4 / 784.1 MB (−14.4%) |
| median (timed executions) | 3.209 / 3.214 s | 3.168 / 3.176 s |
| timed executions | 3.192–3.243 s | 3.133–3.238 s |

**In-process profile:**

- A scratch `go test` runner (not committed) linked into each build ran Q9 three times per
  process and read the full Arrow stream. Two processes per build ran in ABBA order with
  `-cpuprofile`, `-memprofile` and `-memprofilerate 65536`.
- Allocation is `runtime.MemStats` `TotalAlloc` / `Mallocs` per run.
- "GC CPU" is the cumulative CPU-profile samples under `gcBgMarkWorker`, `gcAssistAlloc`,
  `bgsweep` and `bgscavenge`, over the whole process.

| | main `a074a9ad` | this change |
|---|---:|---:|
| allocated per run | 903.7–915.8 MB | 772.2–784.3 MB (−14.5%) |
| mallocs per run | 12.13–12.18M | 11.47–11.52M (−5.4%) |
| run time | 3.17–3.26 s | 3.14–3.23 s |
| CPU samples per process | 9.77 / 9.50 s | 9.02 / 8.74 s (−7.8%) |
| GC CPU / samples | 2.46 s (25.2%) / 2.40 s (25.3%) | 2.39 s (26.5%) / 2.01 s (23.0%) |

Allocation sites (`alloc_space`, the first process of each build, three runs; process totals
2,605 → 2,228 MB):

- **main:** `decodeRowCapacity` allocated 763 MB, the row maps (29%). `fetchRowsChunk`'s raw
  reply maps allocated 285 MB (11%).
- **This change:** `hashReplyLayout.decodeInto` allocated 552 MB and `scanIter.rowMap` 123 MB.
  `fetchRowsChunk` no longer appears among the sites, because directory and candidate pages
  are decoded positionally (`keepReplies`, 863 MB cumulative).

Reading:

- Bytes per row read fell: −14.4% per execution, with the raw reply maps gone from those
  pages.
- **The GC share did not fall.** It was 25.2% and 25.3% on main and 26.5% and 23.0% here;
  the change's two processes differ more from each other than the builds' means do.
- GC CPU and total CPU samples fell by similar fractions.
- The 1.2% lower median latency is within the spread of individual executions.
- The issue's "lower GC share" criterion is not met on this route. Further reductions need
  the column-typed or batch representations the issue lists.

## Row decode benchmark

Environment: macOS ARM64 (Apple M5 Max, 18 CPUs), Go 1.27.4, no Redis server and no Docker
fixture. Other sessions shared the host. These are in-process decode measurements, not query
timings.

`BenchmarkJoinRowDecode` (`go/join_row_decode_bench_test.go`) decodes four pages of 256
prebuilt HMGET replies per shape. Each reply's fields are `__rowid`, the shape's columns and
the tombstone, as a snapshot directory page requests them. One op is one row read. Shapes:

- `fact_lineitem`: 3 BIGINT and 3 DECIMAL(15,2) columns.
- `fact_lineitem_owned`: the same columns, with the owned-fact capacity hint of 18 entries.
- `fact_lineitem_owned_residual`: the same, with `l_partkey < 10001`, which keeps about 5% of
  rows.
- `dim_orders`: BIGINT and DATE.
- `dim_partsupp`: 2 BIGINT and DECIMAL.
- `dim_part_like_residual`: BIGINT and VARCHAR(55), with `p_name LIKE '%green%'`, which keeps
  1 row in 20.

`reply_map` is the `aggRow` path: `fetchRowsChunk`'s reply maps and the directory checks, then
`scanIter.keep`. `positional` is the new path: the reply page copy that `fetchRowSlices` makes,
`keptReplies`, then `keepReplies`.

Command, run in `go/`:

```
env -u REDIS_URI go test -run '^$' -bench BenchmarkJoinRowDecode -benchmem -benchtime 400000x -count 5 .
```

Before: an archive of `a074a9ad` with the same benchmark file, minus the `positional`
sub-benchmark (its functions do not exist on main) and with `snapshotReplyFields` written out.
After: this change. B/op and allocs/op were identical in all five runs. ns/op is the mean of
five runs.

| shape | main `reply_map` | this change, `reply_map` | this change, `positional` |
|---|---:|---:|---:|
| fact_lineitem | 1868 B, 16 allocs, 809 ns | 1756 B, 16, 815 ns | **1436 B, 14, 662 ns** |
| fact_lineitem_owned | 2596 B, 18, 890 ns | 2484 B, 18, 874 ns | **2164 B, 16, 764 ns** |
| fact_lineitem_owned_residual | 2596 B, 18, 1061 ns | 591 B, 8, 709 ns | **272 B, 6, 570 ns** |
| dim_orders | 1109 B, 7, 373 ns | 1061 B, 7, 361 ns | **741 B, 5, 261 ns** |
| dim_partsupp | 1309 B, 10, 504 ns | 1245 B, 10, 477 ns | **925 B, 8, 384 ns** |
| dim_part_like_residual | 1429 B, 8, 611 ns | 695 B, 3, 480 ns | **375 B, 1, 383 ns** |

Snapshot directory and candidate pages decoded by `keep`'s ordinary path take the positional
column. Other consumers, and the FT.AGGREGATE cursor and `directKeys` paths, take the
`reply_map` column. Against main, the shapes without a residual save 368–432 B and 2
allocations per row read positionally (17–33%). The two residual shapes reject most rows, and
their rows read save 1054–2324 B and 7–12 allocations on average (74–90%). On the `aggRow` path,
the 144-byte `Value` alone saves 16 B per decoded entry (112 B for the 7 entries of
`fact_lineitem`).

## Map layout

A scratch module (not committed) measured `map[string]V` construction for several value
sizes. The table and its reading are in the [spec](spec.md).

## Unit checks

Run in `go/` on the final tree:

| command | outcome |
|---|---|
| `gofmt -l .` | no output |
| `go vet ./...` | exit 0, no findings |
| `env -u REDIS_URI go test -count=1 -p 1 -v ./...` | exit 0; 10 packages: 5 `ok`, 5 without test files; 0 failures |

`-v` was added only to count skips. The run reported 2658 `--- PASS` and 1718 `--- SKIP` lines,
including subtests; 1106 of the skips are top-level tests. These skips are expected without a
server. The most common reasons are `set REDIS_URI to run SQL integration tests` (634),
`set REDIS_SNAPSHOT_URI to a disposable Redis Software database` (334) and
`set REDIS_SNAPSHOT_CLUSTER_URI ...` (33). The new tests ran and passed, with no skips:

- `TestValueLayout`
- `TestHashReplyLayoutMatchesMapDecode`
- `TestHashReplyLayoutDeclines`
- `TestKeepRepliesMatchesKeepAndOwnership`
- `TestRejectedRowReusesMap`
- `TestKeepRepliesFallbackChargesSameBudget`
- `TestSnapshotRepliesMatchNext`
- `TestSnapshotScanDecodesRepliesPositionally`

`TestSnapshotRepliesMatchNext` has no `candidates/vanished` case, because opening a candidate
scan already fails for a candidate absent from its directory.

## Limitations

- No Redis integration suite, ADBC validation or pgdiff ran. The only Redis check is the Flex
  Q9 profile above. That profile used linux/arm64 shared-library builds; the cgo `go/pkg`
  boundary is outside `./...` and unchanged.
- The Q9 profile covers one query at SF 0.1 on one Flex shard, not RAM, SF1 or several shards.
- These benchmark numbers cover row decode only, from prebuilt replies. They exclude go-redis
  reply parsing, which both paths share, and the join consumers' own maps.
- A malformed HMGET reply width now fails with `StatusInternal` on the positional path. See the
  [spec](spec.md#risks).
