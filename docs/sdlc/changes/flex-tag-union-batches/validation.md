# Validation

2026-12-05 (UTC). Change: first version `6adbe109`, revision `82cc5fa0`, on base main `44424e9d`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.**
- **Sizing TAG key mirror unions like NUMERIC range unions** (#835's rule) was measured and rejected. It made Q8's `orders` read 3.6 times slower and three `lineitem` reads 0.1-0.2 s slower.
- **Reading a TAG union as at least one batch per Search worker**, where main reads it as fewer, made three reads faster alone, Q7's `orders` read from 0.94 to 0.35 s.
- **Under the harness protocol**, cutting these reads into one batch per worker made Q7, Q8 and Q3 faster, but made Q9 0.5-0.7 s slower in two ABBA passes in opposite orders. Q9's read is the one over Search's result limit.
- **The revision** keeps main's batches over the limit. Against main it made Q7 0.65 s faster, Q8 0.1 s and Q3 0.2 s, with Q9 and Q5 equal, since their queries are main's.

## Deployment

- **Host.** The Q3/Q10 workstream's EC2 host: one m7gd.4xlarge (16 vCPU Graviton, 64 GiB, local NVMe).
- **Server.** Redis Software 8.8.0 in Docker. One Flex v2 database with Search on disk (`bigstore_version` 2, `search_on_bigstore`): 1 shard, 64 GiB with 8 GiB in RAM, noeviction, TLS, AOF every second, Search disk settings 8% / 2% / 3 MiB per index.
- **QPF.** `bin/qpf-verify` read the management API at 02:32:54Z (before the probes), 02:46:51Z (before the harness runs), 03:01:00Z, 03:03:01Z and 03:10:09Z (between them), 03:11:28Z and 03:23:28Z (before and after the revision's runs) and 03:28:09Z (after the integration tests). Each time it found active 4x QPF, 6 Search workers, `mnp` routing, 32 connections, 1 shard, noeviction, TLS, Flex v2 with Search on disk and the 8 / 2 / 3 Search disk settings, with no failed check.
- **Client.** The harness client container (4 CPU, 8 GiB) in the server container's Linux network namespace, not through a published port.
- **Data.** TPC-H SF1 (8,661,245 rows) as managed tables, loaded on 2026-12-04 with #834's driver (`9bed3111`), so every integer column's index has its TAG key mirror. `lineitem` had 2 disk GC cycles. This load had no rewrite of unchanged rows (#809); it is the load measured in [flex-q3-q10-tag-key-mirror](../flex-q3-q10-tag-key-mirror/validation.md#load-and-compaction).
- **Builds**, both on the host with `make build`, which keeps the version linker flag:
  - main `44424e9d` (`v0.0.32-229-g44424e9d`, SHA-256 `3e582956…`);
  - the first version `6adbe109` (`v0.0.32-230-g6adbe109`, SHA-256 `e0bbad32…`);
  - the revision `82cc5fa0` (`v0.0.32-232-g82cc5fa0`, SHA-256 `fa7ccf16…`).
- **Harness.** `benchmarks/olap-release` from main `44424e9d` for every build, which keys the compaction gate by attribute name (#834).
- Nothing else ran on the host during the probes and the harness runs. The integration tests ran after them, on a separate database ([Tests](#tests)).

## What main sends

Q5, Q9, Q2, Q7 and Q8 ran once each on main (300 s deadline, fully fetched), with `SLOWLOG` captured: every Search command over 10 ms, with each argument's first 128 bytes and its length. Q3 was captured the same way later, before the revision's harness runs. On this mirrored load:

| Read | Union on the mirror | Rest of the query | Batches | Search per batch |
|---|---|---|---:|---:|
| Q5 `lineitem` | 46,008 `l_orderkey` (ASIA customers' 1994 orders) | 2,003 ASIA `l_suppkey` | 6 | 0.50-0.54 s |
| Q9 `lineitem` | 10,664 `l_partkey` (green parts) | none | 4 | 0.52-0.81 s |
| Q7 `orders` | 12,008 `o_custkey` (FRANCE, GERMANY) | none | 1 | 0.79 s |
| Q7 `lineitem` | 121,324 `l_orderkey` | `@l_shipdate:[9131 9861]`, 798 `l_suppkey` | 15 | 0.23-0.51 s |
| Q8 `orders` | 29,952 `o_custkey` (AMERICA) | `@o_orderdate:[9131 9861]` | 4 | 0.57-0.67 s |
| Q8 `lineitem` | 91,179 `l_orderkey` | 1,451 `l_partkey` | 12 | 0.04-0.21 s |
| Q2 `partsupp` | 1,987 `ps_suppkey` (EUROPE), with 747 `ps_partkey` | | 1 | 0.08 s |
| Q3 `orders` | 30,142 `o_custkey` (BUILDING) | `@o_orderdate:[-inf (9204]` | 4 | 0.78-0.92 s |
| Q3 `lineitem` | 147,126 `l_orderkey` | `@l_shipdate:[(9204 +inf]` | 18 | 0.25-0.31 s |

- **Q5 is not the assumed read.** Its `lineitem` demand is the orders branch's keys, not the 2,003 ASIA suppliers alone, and it is read as 6 batches, not 3. Q5 took 7.4 s, and 7.1 s under the harness ([below](#harness-protocol)), against 26-32 s for #835's measurements on unmirrored indexes.
- **Q3's key counts** are from its batches' byte lengths: main's `orders` batches are 3 × 8,192 keys and a last batch of 39,012 bytes, 5,566 six-digit keys.
- **The rest of the query** is the demand's other conjuncts: TAG unions of other mirrored columns, and NUMERIC ranges of the fact's own filters.
- The reads are a small part of each query. Q9 took 83.1 s on its first run in the session and 26.1 s on its second; Q2 took 38.7 s, most of it in 461 `FT.SEARCH * LIMIT 0 0` counts on `supplier` (15 ms each), which this change does not touch.

## Search batches

A probe in the client container wrote each read's queries from the DuckDB source, as `keyTagUnionQuery` and `flexUnionJoin` write them. It read them with the driver's per-batch pipeline: `FT.INFO`, `FT.SEARCH … NOCONTENT LIMIT 0 min(n, 1000000) TIMEOUT 0 DIALECT 2`, `FT.INFO`, 6 batches at a time, in key order, a new batch starting as soon as one finished. `n` is the read's row budget, 2,000,000 for `lineitem` and 750,000 for `orders`. Every trial returned the same total count, and every batch fit its limit. Main's batches had exactly the byte lengths SLOWLOG recorded.

Shapes:
- **main**, as `flexUnionBatchesFor` writes it today.
- **rule**, #835's `flexUnionBatchSize` applied to the TAG union: `min(main's size, max(32, the rest's | count, ceil(keys / 48)))` keys, even batches.
- **even B**, B even batches.

Two rounds, in ABBA order of the shapes, wall seconds per read:

| Read | main | rule | even 6 | even 12 | even 24 | even 48 |
|---|---|---|---|---|---|---|
| Q5 `lineitem` | 0.42, 0.38 (6) | 0.55, 0.56 (23) | 0.39, 0.37 | 0.45, 0.44 | 0.53, 0.56 | 0.78, 0.77 |
| Q9 `lineitem` | 1.09, 1.06 (4) | 0.89, 0.88 (48) | 0.86, 0.92 | 0.83, 0.89 | 0.86, 0.85 | = rule |
| Q7 `orders` | 0.95, 0.95 (1) | 0.24, 0.24 (48) | 0.32, 0.35 | 0.32, 0.30 | 0.28, 0.28 | = rule |
| Q7 `lineitem` | 0.99, 0.93 (15) | 1.10, 1.12 (48) | 0.94, 0.95 | 0.82, 0.84 | 0.92, 0.93 | = rule |
| Q8 `orders` | 0.78, 0.81 (4) | **2.92, 2.92** (48) | 0.74, 0.75 | 1.09, 1.11 | 1.78, 1.77 | = rule |
| Q8 `lineitem` | 0.48, 0.45 (12) | 0.65, 0.66 (48) | 0.48, 0.46 | 0.44, 0.43 | 0.51, 0.51 | = rule |

- **The NUMERIC rule loses.** Its floor sees only the rest's `|` operators: Q8's `orders` rest is one `o_orderdate` range, so the rule cut it into 48 batches. That range cost about 0.36 s of Search in every batch, 17.4 s in all against 3.0 s for main's 4. Where the rest is a TAG union (Q5, Q8 `lineitem`), the floor kept the batches larger, but the rule was still 0.15-0.2 s slower than main.
- **More batches than workers rarely helps.** Only Q7's `orders` read, with no rest, was fastest at 48 batches (0.24 s against 0.32-0.35 s at 6).
- **Fewer batches than workers leaves workers idle.** Q7's `orders` read, one query on one worker, and the 4 batches of Q9's and Q8's, gained from 6 batches.

Then the rule this change implements ("workers": at least one even batch per worker, of at least 1,024 keys, where main's size gives fewer than 6) against main, 4 rounds in ABBA order:

| Read | Batches, main → workers | main | workers |
|---|---|---|---|
| Q7 `orders` | 1 → 6 | 0.95, 0.96, 0.93, 0.90 | **0.35, 0.35, 0.35, 0.35** |
| Q9 `lineitem` | 4 → 6 | 1.07, 1.05, 1.07, 1.06 | **0.91, 0.92, 0.91, 0.91** |
| Q8 `orders` | 4 → 6 | 0.81, 0.79, 0.83, 0.82 | **0.74, 0.74, 0.72, 0.73** |
| Q5 `lineitem` | 6 → 6 | 0.43, 0.37, 0.38, 0.38 | 0.39, 0.37, 0.38, 0.37 |
| Q7 `lineitem` | 15 → 15 even | 0.93, 0.95, 0.95, 0.96 | 0.998, 0.98, 0.97, 0.97 |
| Q8 `lineitem` | 12 → 12 even | 0.48, 0.45, 0.45, 0.44 | 0.44, 0.43, 0.43, 0.43 |

- The probe's "workers" shape cut every read into even batches. The implemented rule keeps main's batches, byte for byte, where main has 6 or more: Q5's, Q7's and Q8's `lineitem` reads. Even batches of the same count were 2-4 % slower for Q7's `lineitem` read and 2-4 % faster for Q8's, so they were left as main writes them.
- The first version's Q9 batches were 5 × 1,778 and 1 × 1,774 keys. The probe's were 1,777-1,778. The revision keeps main's 4 × 2,666 ([below](#revision-82cc5fa0)).

## Harness protocol

The harness's single-query protocol (`benchmarks/olap-release`): a fresh folder, the harness's setup with `--reuse-loaded --load-only` (recount and compaction gate), then `--query`: one warm-up and three timed runs under the 60 s deadline, each fully fetched and validated against DuckDB. Every run below returned `redis_status` `ok`, with the expected rows. Builds alternate in ABBA order per query, with `bin/qpf-verify` before and after each sequence. Seconds: the median of the three timed runs, then the runs.

### First version (`6adbe109`)

It cut every TAG union with fewer than 6 batches into 6, over the result limit too.

| Query | Changed reads | main | first version | first version | main |
|---|---|---|---|---|---|
| Q5 | none | 7.12 (7.12, 7.16, 6.88) | 7.16 (7.16, 7.16, 6.94) | 7.12 (7.18, 7.08, 7.12) | 7.09 (7.14, 7.07, 7.09) |
| Q7 | `orders` 1 → 6 | 5.40 (5.35, 5.40, 5.51) | **4.86** (4.86, 4.78, 4.89) | **4.82** (4.82, 4.96, 4.74) | 5.44 (5.39, 5.47, 5.44) |
| Q8 | `orders` 4 → 6 | 4.25 (4.25, 4.24, 4.25) | **3.99** (3.99, 4.17, 3.98) | **4.00** (4.00, 3.99, 4.00) | 4.15 (4.15, 4.15, 4.32) |
| Q3 | `orders` 4 → 6 | 7.45 (7.45, 7.52, 7.45) | **7.07** (7.27, 7.07, 7.03) | **7.16** (7.19, 7.16, 7.09) | 7.41 (7.43, 7.41, 7.29) |
| Q9 | `lineitem` 4 → 6 (over the limit) | 25.49 (25.44, 25.66, 25.49) | *26.08* (26.19, 26.08, 25.92) | *26.20* (26.20, 26.24, 26.18) | 25.72 (25.61, 25.93, 25.72) |

The sequence ran from 02:46:51Z to 03:01:00Z. Q9 was then repeated in the other order, 03:03:01Z to 03:10:09Z:

| Query | first version | main | main | first version |
|---|---|---|---|---|
| Q9 | *26.20* (26.04, 26.24, 26.20) | 25.76 (25.76, 25.81, 25.44) | 25.49 (25.44, 25.62, 25.49) | *26.32* (26.37, 26.32, 26.08) |

- Q7, Q8 and Q3 were faster, by about 0.58, 0.2 and 0.3 s.
- Q9 was slower in all 4 first-version runs, by 0.5-0.7 s against the main runs beside them, although its `lineitem` read alone was 0.15 s faster ([above](#search-batches)). Its 6 batches may compete with the query's other Search reads; the cause was not isolated.
- Q5's queries are byte-identical, and its times equal.
- Commands per run stayed within 24 of each other for each query, across both builds (2,853,710-2,853,734 for Q9).

### Revision (`82cc5fa0`)

Over the result limit it keeps main's batches, so Q9's and Q5's queries are main's byte for byte. Within the limit it reads as the first version.

| Query | Changed reads | main | revision | revision | main |
|---|---|---|---|---|---|
| Q9 | none | 25.64 (25.68, 25.56, 25.64) | 25.50 (25.50, 25.66, 25.32) | 25.79 (25.79, 25.82, 25.75) | 25.58 (25.58, 25.48, 25.63) |
| Q7 | `orders` 1 → 6 | 5.39 (5.43, 5.37, 5.39) | **4.71** (4.67, 4.71, 4.75) | **4.76** (4.76, 4.75, 4.78) | 5.39 (5.34, 5.48, 5.39) |
| Q8 | `orders` 4 → 6 | 4.20 (4.21, 4.06, 4.20) | **3.99** (3.99, 4.05, 3.97) | 4.12 (3.93, 4.12, 4.13) | 4.10 (4.10, 4.15, 4.09) |
| Q3 | `orders` 4 → 6 | 7.54 (7.50, 7.54, 7.59) | **7.31** (7.29, 7.31, 7.36) | **7.28** (7.35, 7.17, 7.28) | 7.40 (7.34, 7.44, 7.40) |

The sequence ran from 03:11:28Z to 03:23:28Z, after the Q3 capture.
- Q9 equal: 25.50 and 25.79 s against 25.64 and 25.58 s, with the same commands per run (2,853,725 for both builds, then 2,853,734 for main's second).
- Q7 0.65 s faster, Q3 0.18 s, as with the first version.
- Q8 0.1 s faster, less than the first version's 0.2 s. Its second revision run (4.12 s) was within main's range.
- Q5 was not repeated: its queries are main's under both versions, and it was equal under the first.

## Tests

- **Unit-only suite:** `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...` passed at `6adbe109` and again at the revision; integration tests skipped without Redis. `gofmt -l` and `go vet` reported nothing.
- **Fail first:**
  - `TestFlexTagUnionPartsMeasuredShapes` fails with main's `go/flex_union_batches.go` (`twice the minimum: batches [], want [1024 1024]`).
  - With the first version's file, it fails on Q9 over the limit (`batches [1778 1778 1778 1778 1778 1774], want [2666 2666 2666 2666]`). `TestSnapshotQueryFits` fails too (`6 batches over the limit`), and so does `TestFlexTagUnionBatches`.
  - All three pass with the revision.
- **Flex integration:** ran from 03:25Z to 03:28Z, after all timing, on a separate disposable Flex database on the host's cluster, then deleted.
  - **Database:** `adbc-flex-it`: Redis 8.8, 1 shard, 1 GiB with 256 MiB in RAM, Search on disk, TLS, noeviction, verified 4x QPF.
  - **Binary:** a Linux arm64 test binary of the revision's sources, built before the Q3 case was added to `TestFlexTagUnionPartsMeasuredShapes`.
  - **Command:** `-test.run '^(TestSQLFlex.*|TestFlexAutoDetectOnFlex)$' -test.count=1 -test.v`, run in the server's network namespace with `REDIS_URI` and `REDIS_FLEX_URI` set to that database.
  - **Result:** all 14 tests passed (178 s), with no skips. They include `TestSQLFlexTagKeyMirror`, `TestSQLFlexKeyUnionBatches`, `TestSQLFlexSnowflakeFactPrefetch`, `TestSQLFlexStarSplitsCandidatesOverResultLimit` and `TestSQLFlexSnowflakeSharedCandidates`.
  - **Not run:** the snapshot suite (`REDIS_SNAPSHOT_URI`) and the full Software suite.

## Not established

- SSB and TPC-DS reads with mirrors were not measured: no such load was available.
- The probes read each demand alone. Under the harness, other Search reads of the same query can share the workers.
- **Why Q9 lost with 6 over-limit batches** was not isolated. The revision keeps main's batches over the limit for every query, measured only on Q9's read. Q5's, Q7's, Q8's and Q3's over-limit `lineitem` reads already had 6 or more batches.
- Absolute times are from one host and one load. Q9's first run after the host had been idle took 83 s, so compare only the ABBA pairs.
