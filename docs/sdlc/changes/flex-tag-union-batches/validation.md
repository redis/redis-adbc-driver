# Validation

2026-12-05 (UTC). Change: `6adbe109` on base main `44424e9d`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.** Sizing TAG key mirror unions like NUMERIC range unions (#835's rule) was measured and rejected. It made Q8's `orders` read 3.6 times slower and three `lineitem` reads 0.1-0.2 s slower. Reading a TAG union as at least one batch per Search worker, where main reads it as fewer, made three reads faster (Q7's `orders` read from 0.94 to 0.35 s) and changed no other read's queries. HARNESS_SUMMARY

## Deployment

- **Host.** The Q3/Q10 workstream's EC2 host (tpch-q3q10): one m7gd.4xlarge (16 vCPU Graviton, 64 GiB, local NVMe).
- **Server.** Redis Software 8.8.0 in Docker. One Flex v2 database with Search on disk (`bigstore_version` 2, `search_on_bigstore`): 1 shard, 64 GiB with 8 GiB in RAM, noeviction, TLS, AOF every second, Search disk settings 8% / 2% / 3 MiB per index.
- **QPF.** `bin/qpf-verify` read the management API at 02:32:54Z (before the probes), 02:46:51Z (before the harness runs) and QPF_AFTER (after them). Each time it found active 4x QPF, 6 Search workers, `mnp` routing, 32 connections, 1 shard, noeviction, TLS, Flex v2 with Search on disk and the 8 / 2 / 3 Search disk settings, with no failed check.
- **Client.** The harness client container (4 CPU, 8 GiB) in the server container's Linux network namespace, not through a published port.
- **Data.** TPC-H SF1 (8,661,245 rows) as managed tables, loaded on 2026-12-04 with #834's driver (`9bed3111`), so every integer column's index has its TAG key mirror. `lineitem` had 2 disk GC cycles. This load had no rewrite of unchanged rows (#809); it is the load measured in [flex-q3-q10-tag-key-mirror](../flex-q3-q10-tag-key-mirror/validation.md#load-and-compaction).
- **Builds**, both on the host with `make build`, which keeps the version linker flag:
  - main `44424e9d` (`v0.0.32-229-g44424e9d`, SHA-256 `3e582956…`);
  - this change `6adbe109` (`v0.0.32-230-g6adbe109`, SHA-256 `e0bbad32…`).
- **Harness.** `benchmarks/olap-release` from main `44424e9d` for both builds, which keys the compaction gate by attribute name (#834).
- Nothing else ran on the host during the probes and the harness runs.

## What main sends

Q5, Q9, Q2, Q7 and Q8 ran once each on main (300 s deadline, fully fetched), with `SLOWLOG` captured: every Search command over 10 ms, with each argument's first 128 bytes and its length. On this mirrored load:

| Read | Union on the mirror | Rest of the query | Batches | Search per batch |
|---|---|---|---:|---:|
| Q5 `lineitem` | 46,008 `l_orderkey` (ASIA customers' 1994 orders) | 2,003 ASIA `l_suppkey` | 6 | 0.50-0.54 s |
| Q9 `lineitem` | 10,664 `l_partkey` (green parts) | none | 4 | 0.52-0.81 s |
| Q7 `orders` | 12,008 `o_custkey` (FRANCE, GERMANY) | none | 1 | 0.79 s |
| Q7 `lineitem` | 121,324 `l_orderkey` | `@l_shipdate:[9131 9861]`, 798 `l_suppkey` | 15 | 0.23-0.51 s |
| Q8 `orders` | 29,952 `o_custkey` (AMERICA) | `@o_orderdate:[9131 9861]` | 4 | 0.57-0.67 s |
| Q8 `lineitem` | 91,179 `l_orderkey` | 1,451 `l_partkey` | 12 | 0.04-0.21 s |
| Q2 `partsupp` | 1,987 `ps_suppkey` (EUROPE), with 747 `ps_partkey` | | 1 | 0.08 s |

- **Q5 is not the assumed read.** Its `lineitem` demand is the orders branch's keys, not the 2,003 ASIA suppliers alone, and it is read as 6 batches, not 3. Q5 took 7.4 s, and 7.1 s under the harness ([below](#harness-protocol)), against 26-32 s for #835's measurements on unmirrored indexes.
- **The rest of the query** is the demand's other conjuncts: TAG unions of other mirrored columns, and NUMERIC ranges of the fact's own filters.
- The reads are a small part of each query. Q9 took 83.1 s on its first, cold run and 26.1 s on its second; Q2 took 38.7 s, most of it in 461 `FT.SEARCH * LIMIT 0 0` counts on `supplier` (15 ms each), which this change does not touch.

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
- Q9's implemented batches are 5 × 1,778 and 1 × 1,774 keys. The probe's were 1,777-1,778.

## Harness protocol

HARNESS_TABLE

## Tests

- **Unit-only suite:** `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...` passed at `6adbe109`; integration tests skipped without Redis. `gofmt -l` and `go vet` reported nothing.
- **Fail first:** `TestFlexTagUnionPartsMeasuredShapes` fails with main's `go/flex_union_batches.go` (`twice the minimum: batches [], want [1024 1024]`) and passes with the change.
- **Flex integration:** FLEX_TESTS

## Not established

- SSB and TPC-DS reads with mirrors were not measured: no such load was available.
- The probes read each demand alone. Under the harness, other Search reads of the same query can share the workers.
- Absolute times are from one host and one load. Q9's first run after the host had been idle took 83 s, so compare only the ABBA pairs.
