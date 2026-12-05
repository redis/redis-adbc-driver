# Validation

2026-12-04 (UTC). Base: main `17573a06` (driver code as at `42ef6b47`). Change: `c300b62e`. The branch's later commits add these records, merge main `ad721b72` (as `e0853702`) and update one test from main ([below](#after-merging-main)), then merge main `5984f285` and fix a regression from the first merge ([below](#after-merging-main-again)). See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.**
- **TPC-H SF1 Q5 on Software Flex** already validated on main, since [#801](https://github.com/redis/redis-adbc-driver/issues/801). With the change it is faster: in ABBA order, the change's medians were **26.49 s and 26.18 s**, main's 31.75 s and 32.14 s: 5.6 s, or 17%, less. All runs validated against DuckDB.
- **Q5's candidate read,** the same 1,201,113 `lineitem` keys: **9.8 s** as 48 batches of 34 ranges, instead of 15.6 s as 7 batches of 256, on this host. On a second, clean load it went from 3.4–3.5 s to 2.5–2.6 s.
- **No union read more than 0.1 s slower than main,** on any of three hosts (this one, a clean load and a second rewritten load), across Q5's, Q9's, Q7's and Q2's demands ([below](#batch-size-rule)).
- **Q2:** unchanged in ABBA order (41.59 s and 41.57 s against main's 41.58 s and 41.47 s), with the same Redis commands. A first version, batches of at most 32 ranges, made it 2.0 s slower ([below](#first-version-batches-of-at-most-32)).
- **Whole TPC-H SF1 suite:** the same 13 of 22 queries validated with each build, with the same rows read and plans. Q5 (31.51 → 26.24 s), Q7 (17.25 → 13.60 s) and Q8 (22.80 → 15.35 s) were faster; no other validated query was slower beyond run-to-run variation ([below](#the-rule-harness-protocol)).
- **After merging main again** (`5984f285`, with TAG key mirrors), in ABBA order: Q5 26.33 s and 26.43 s against main's 31.68 s and 31.82 s; Q2 equal. That merge also restores 256-key batches for Q21's keyed semi-join, which the first merge had cut to 32 ([below](#after-merging-main-again)). With TAG key mirrors, this change applies only to NUMERIC range unions, such as those of the indexes measured here ([spec](spec.md#tag-key-mirror-unions)).
- **After merging main** (`ad721b72`), in ABBA order: Q5 26.22 s and 26.29 s against new main's 31.72 s and 31.86 s; Q2 41.68 s and 41.73 s against 41.88 s and 41.48 s. A test that main added expected main's batch sizes; it now follows the rule ([below](#after-merging-main)).
- **Per-row commands** were not the lever. In main's Q5 the row reads, after the candidate read, keep the shard's main thread at one core. The orders date filter's demand (about 227,000 order keys) is far over the 16,384-term limit for a fact's key demand, so it stays a residual predicate.
- **This host's `lineitem` Search is slower than a clean load's:** 3× the Search work for Q5's demand, 5× for Q7's, 19× for Q9's. Its `orders` and `partsupp` unions cost the same as the clean load's. Timings here are on that index.
  - Its index had the operator-approved 20,000-row rewrite ([Deployment](#deployment)).
  - After the rewrite it compacted to 272,183 keys on its largest NUMERIC field. The fleet's other rewritten host had 273,025, and the four hosts without a rewrite 222,497–223,586 (the clean load here: 222,504).

## Profile of main's Q5

The harness's single-query protocol on main validated Q5 at a **31.27 s** median. Then one profiled run with a 300 s deadline, a per-second execution-diagnostics timeline and per-second `top` on the host. Warm (17:43Z), it took 31.3 s:

| Time | Phase | Server CPU |
|---|---|---|
| 0–6 s | dimension reads (`customer`, `orders`, ASIA `supplier`) | under one core |
| 6–22 s | `lineitem` candidate read: 7 batches, 6 at a time | 6 cores (six Search workers) for 6 s, then falling to one core for the last 4–5 s |
| 22–31 s | 1,201,113 candidate rows, 4,692 chunks of 256, 32 workers | one core (the shard's main thread), about 140,000 rows/s |

The first, cold run (17:30Z, 43.8 s) had about 28% iowait during its reads, and the same one-batch tail in its candidate read. The client container used at most 1.3 cores.

## Search batches

Timed directly with redis-py from a client container in the server's network namespace, with the driver's pipeline for each batch (`FT.INFO`, `FT.SEARCH … NOCONTENT LIMIT 0 1000000 TIMEOUT 0 DIALECT 2`, `FT.INFO`). The next batch started, in key order, as soon as one of 6 finished. Demands are from the DuckDB source. Every trial of a demand returned the same row count.

**Q5's demand on this host** (2,003 ASIA suppliers, 1,608 `l_suppkey` ranges, 1,201,113 rows). Each batch read alone, in key order:

| Split | Batch times |
|---|---|
| main's 7 × 256 | 3.80, 4.73, 10.00, 6.59, 6.84, **15.28**, 6.47 s (the last, 72 ranges: 54,313 rows) |
| 12 even batches of 134 | 1.81 … 3.80, 2.56, 8.33, **12.13** s |

So a matched row cost about 18 µs at the lowest supplier keys and 122 µs at the highest. 6 or 12 even batches (20.8 s and 17.3 s, 6 at a time) were slower than main's split.

**Fixed batch sizes on this host,** two rounds in opposite orders (read time, Search work in all, longest batch):

| Demand | 256 | 128 | 64 | 32 |
|---|---|---|---|---|
| Q5 (1,608 ranges) | 15.58 / 15.56 s; 55.4 s; 15.5 s | 17.00 / 16.86 s; 55.0 s; 12.1 s | 11.90 / 11.88 s; 55.7 s; 6.2 s | **9.99 / 9.96 s**; 56.2 s; 3.2 s |
| Q9 (10,037 `l_partkey` ranges, 319,404 rows) | 51.76 / 51.62 s; 279 s; 24.0 s | 50.82 / 50.91 s; 280 s; 12.2 s | 50.30 / 50.23 s; 282 s; 6.1 s | **48.83 / 48.52 s**; 283 s; 3.1 s |

On the clean load (below), Q9's union took 2.4–2.6 s at 256 and 128, 2.7 s at 64 and 2.8–2.9 s at 32: there each batch's fixed cost outweighs the tail.

### Batch size rule

256 (main), 32 (the first version) and the rule's size (`flexUnionBatchSize`), two rounds in opposite orders on each host. Each cell: read time of both rounds, Search work in all, longest batch.

- **This host** (rewritten `lineitem` index), 19:22–19:29Z, active 4x QPF verified before and after.
- **Clean load:** the Q9 workstream's EC2 host, same profile, TPC-H SF1 loaded into a new database at main `42ef6b47`; `lineitem` compacted on its own (2 GC cycles) and was never rewritten. Run there by that workstream at 19:26–19:27Z, with nothing else running and active 4x QPF verified before and after.
- **Second rewritten load:** the Q1 workstream's host, whose `lineitem` index had the same rewrite. One round, run there by that workstream at 19:55–19:59Z, with nothing else running and active 4x QPF verified before and after. Its times are within 1 s of this host's (below the table).

| Demand | Host | 256 (main) | 32 | Rule |
|---|---|---|---|---|
| Q5, `lineitem` ASIA suppliers, 1,608 ranges | this | 15.59 / 15.90 s; 55.6–56.2 s; 15.9 s | 10.02 / 10.02 s; 56.2–56.6 s; 3.3 s | **9.81 / 9.85 s** (48 × 34); 56.6–56.8 s; 3.4 s |
| | clean | 3.42 / 3.51 s; 19.2–20.0 s; 3.4 s | 2.65 / 2.67 s; 15.6–15.7 s; 0.39 s | **2.64 / 2.55 s**; 14.7–15.1 s; 0.42 s |
| Q9, `lineitem` parts, 10,037 ranges | this | 51.53 / 51.54 s; 281 s; 24.0 s | 48.69 / 48.79 s; 283 s; 3.1 s | **47.10 / 47.22 s** (48 × 210); 278 s; 19.6 s |
| | clean | 2.38 / 2.38 s; 13.9 s; 0.47 s | 2.77 / 2.80 s; 16.2 s; 0.17 s | 2.45 / 2.47 s; 13.8 s; 0.43 s |
| Q7, `lineitem` FRANCE/GERMANY suppliers, 743 ranges | this | 11.23 / 11.20 s (3 batches); 24 s; 11.2 s | **5.55 / 5.59 s** (rule: 32); 24 s; 3.0 s | = 32 |
| | clean | 2.01 / 1.84 s; 5.2–5.8 s; 2.0 s | **1.22 / 1.25 s**; 6.9–7.2 s; 0.35 s | = 32 |
| Q7, `orders` FRANCE/GERMANY customers, 11,099 ranges | this | 2.04 / 2.04 s; 7.2 s; 1.07 s | 1.68 / 1.67 s; 7.6 s; 0.59 s | 2.10 / 2.08 s (48 × 232); 7.2 s; 1.11 s |
| | clean | 2.04 / 2.08 s; 7.1–7.2 s; 1.08 s | 1.68 / 1.68 s; 7.6 s; 0.59 s | 2.08 / 2.11 s; 7.1 s; 1.11 s |
| Q2, `partsupp` EUROPE suppliers alone, 1,599 ranges | this | 0.55 / 0.54 s; 2.6 s; 0.43 s | 0.43 / 0.43 s; 2.0 s; 0.12 s | **0.41 / 0.41 s** (48 × 34); 1.9 s; 0.12 s |
| | clean | 1.32 (cold) / 0.54 s; 2.6–7.2 s; 0.42 s (cold: 1.19 s) | 0.42 / 0.42 s; 1.9 s; 0.12 s | **0.43 / 0.41 s**; 2.0–2.1 s; 0.11 s |
| Q2, the same with its 743 part ranges in every batch | this | **0.88 / 0.85 s**; 3.3 s; 0.52 s | 2.99 / 2.98 s; 16.2 s; 0.41 s | = 256 |
| | clean | **0.89 / 0.87 s**; 3.3–3.5 s; 0.56 s | 3.08 / 3.05 s; 16.6–16.7 s; 0.42 s | = 256 |

- **The second rewritten load** matched this host: at 256, Q5's union took 15.94 s (55.7 s of Search) and Q9's 51.00 s (276 s); with the rule's size, 10.03 s and 46.26 s; Q7's `lineitem` union 11.27 s at 256 and 5.45 s at 32. Its `orders` and `partsupp` unions cost what the other hosts' did (2.14 s at 256 and the rule's 232; Q2's with its part union 0.91 s at 256, 3.03 s at 32). So the slower `lineitem` Search follows the rewritten index, not the host.
- The rule's size is never more than 0.1 s slower than main's: Q9's union on the clean load took 2.45–2.47 s against 2.38 s, and Q7's `orders` union 0.04–0.06 s longer on both hosts.
- Q2's part union in every batch is what made the first version slow: at 32 its read cost 16 s of Search instead of 3.3 s, on both hosts.
- Q7's `orders` union is 0.4 s faster at 32 on both hosts; the rule keeps main's cost there.
- Q7's `lineitem` read is over the result limit, where main makes 4 batches of 185–186 ranges rather than the probe's 3 of 256 (see the [spec](spec.md#where-it-applies)).

## First version: batches of at most 32

`00accef7`, not merged: every split union read as batches of at most 32 ranges.

**Q5, harness protocol, ABBA** (the harness's single-query protocol: prepared once per label, then a fresh client per run, a warm-up then three timed runs). Active 4x QPF verified before and after (18:02Z, 18:09Z):

| Run | Library | Warm-up | Timed runs | Median |
|---|---|---|---|---|
| 1 | main | 31.32 s | 31.39 / 31.18 / 31.31 s | 31.31 s |
| 2 | first version | 25.76 s | 25.87 / 25.91 / 25.94 s | **25.91 s** |
| 3 | first version | 25.68 s | 25.54 / 25.53 / 25.67 s | **25.54 s** |
| 4 | main | 31.22 s | 31.02 / 31.07 / 31.12 s | 31.07 s |

All validated, each reading 1,580,719 rows in 4,692 chunks.

**Whole TPC-H SF1 suite,** first version then main (18:10–19:01Z, QPF verified before, between and after). The same 13 queries validated, with the same rows and plans. Q5 (31.71 → 25.88 s), Q7 (17.40 → 13.22 s) and Q8 (22.42 → 15.22 s) were faster. Q2 was 2.0 s slower (41.40 → 43.37 s).

**Q2, ABBA,** 19:08–19:19Z, QPF verified before and after:

| Run | Library | Timed runs | Median | Redis round trips (worker-seconds) |
|---|---|---|---|---|
| 1 | main | 41.17 / 41.41 / 41.49 s | 41.41 s | 39.0 |
| 2 | first version | 43.49 / 43.41 / 43.63 s | 43.49 s | 51.8 |
| 3 | first version | 43.56 / 43.47 / 43.47 s | 43.47 s | 51.8 |
| 4 | main | 41.57 / 41.52 / 41.48 s | 41.52 s | 39.2 |

All validated. So Q2 was 2.0 s slower, with 12.8 s more Redis round trips: about the 13 s more Search that its part union costs in 50 batches instead of 7 ([above](#batch-size-rule)).

## The rule: harness protocol

Q5, then Q2, in ABBA order with the same single-query protocol (19:31–19:50Z), then the whole TPC-H SF1 suite with main (19:50–20:16Z) and with the rule (20:16–20:41Z). Active 4x QPF was verified before, between and after: 19:30:58Z, 19:38:55Z, 19:50:06Z, 20:16:01Z and 20:40:53Z.

**Q5:**

| Run | Library | Warm-up | Timed runs | Median | Redis round trips (worker-seconds) |
|---|---|---|---|---|---|
| 1 | main | 35.84 s | 31.88 / 31.68 / 31.75 s | 31.75 s | 465.9 |
| 2 | rule | 26.45 s | 26.80 / 26.49 / 26.43 s | **26.49 s** | 403.4 |
| 3 | rule | 26.40 s | 26.19 / 26.14 / 26.18 s | **26.18 s** | 402.3 |
| 4 | main | 32.27 s | 32.14 / 31.73 / 32.19 s | 32.14 s | 412.1 |

All validated, each reading 1,580,719 rows in 4,692 chunks. The rule sent 123–126 more Redis commands: its 41 added batches' `FT.INFO`, `FT.SEARCH` and `FT.INFO`.

**Q2:**

| Run | Library | Warm-up | Timed runs | Median | Redis round trips (worker-seconds) |
|---|---|---|---|---|---|
| 1 | main | 41.68 s | 41.69 / 41.58 / 41.47 s | 41.58 s | 39.3 |
| 2 | rule | 41.77 s | 41.59 / 41.63 / 41.57 s | 41.59 s | 39.3 |
| 3 | rule | 41.50 s | 41.54 / 41.67 / 41.57 s | 41.57 s | 39.0 |
| 4 | main | 41.39 s | 41.53 / 41.47 / 41.42 s | 41.47 s | 39.0 |

All validated, with the same Redis commands (959,052–959,055) and round trips: the rule reads Q2's union as main does.

**Whole TPC-H SF1 suite,** `supervise.py tpch --scale-factor 1 --reuse-loaded`, each query in a fresh process: a warm-up, then three timed runs. Main ran first. Each cell is the median and the warm-up's rows read; the plan is the warm-up's, the same with both builds.

| Query | main | rule | Plan |
|---|---|---|---|
| Q1 | timeout, 3,468,544 | timeout, 3,550,208 | partitioned aggregate |
| Q2 | 41.46 s, 925,162 | 41.87 s, 925,162 | streamed snowflake join |
| Q3 | timeout, 4,823,495 | timeout, 4,996,039 | parallel star |
| Q4 | timeout, 4,457,472 | timeout, 4,602,368 | scan |
| Q5 | 31.51 s, 1,580,719 | **26.24 s**, 1,580,719 | parallel star, candidates, 4,692 chunks |
| Q6 | 5.95 s, 114,160 | 6.01 s, 114,160 | aggregate |
| Q7 | 17.25 s, 279,837 | **13.60 s**, 279,837 | parallel star, candidates, 570 chunks |
| Q8 | 22.80 s, 542,390 | **15.35 s**, 542,390 | parallel star, candidates, 171 chunks |
| Q9 | timeout, 2,510,025 | timeout, 2,510,025 | streamed snowflake join |
| Q10 | timeout, 5,100,278 | timeout, 5,201,398 | parallel star |
| Q11 | 1.74 s, 64,154 | 1.72 s, 64,154 | parallel star, candidates, 124 chunks |
| Q12 | 16.58 s, 1,759,560 | 16.50 s, 1,759,560 | parallel star, candidates, 1,014 chunks |
| Q13 | 19.56 s, 1,650,000 | 19.52 s, 1,650,000 | lookup join |
| Q14 | 3.00 s, 275,983 | 3.00 s, 275,983 | parallel star, candidates, 297 chunks |
| Q15 | 4.73 s, 235,954 | 4.72 s, 235,954 | lookup join |
| Q16 | 10.61 s, 841,826 | 10.66 s, 841,826 | scan |
| Q17 | 14.19 s, 12,380 | 14.22 s, 12,380 | parallel star, candidates, 24 chunks |
| Q18 | timeout, 5,261,808 | timeout, 4,983,280 | partitioned aggregate |
| Q19 | 5.08 s, 221,462 | 5.14 s, 221,462 | lookup join |
| Q20 | 51.85 s, 1,010,154 | 54.73 s, 1,010,154 | lookup join |
| Q21 | timeout, 3,958,853 | timeout, 4,204,613 | scan |
| Q22 | 19.17 s, 1,717,933 | 18.95 s, 1,717,933 | scan |

- **Validated:** the same 13 queries with each build. Every failure was a warm-up timeout at the 60 s deadline, with both builds.
- **Faster:** Q5 (−5.3 s), Q7 (−3.7 s) and Q8 (−7.5 s). Every other validated query was within 0.1 s, except Q2 and Q20.
- **Q2** was 0.4 s slower here, after main, with 3 more commands. In ABBA order (above) the two builds are equal.
- **Q20** sends the same Search batches with each build (3 more commands). Its runs fall in two groups on every build and pass, about 50.3–51.9 s and 54.2–54.9 s: main 51.47 / 51.85 / 54.15 s, the rule 54.86 / 54.73 / 50.90 s (first version and main earlier: 54.85 / 50.30 / 54.70 s and 50.78 / 54.72 / 50.91 s).
- **Rows read before a timeout** differed by up to 6% either way (Q18 fewer with the rule, Q21 more); none of those reads candidates differently.

## After merging main

Main moved from `17573a06` to `ad721b72` before the PR, with Flex changes among others (#818, #819, #821, #822, #825). It merged without conflicts, as `e0853702`.

- **Unit-only suite** (the command [below](#unit-and-integration-tests)), `gofmt -l` and `go vet ./...` pass at the merge.
- **Q5 and Q2, ABBA,** new main `ad721b72` against the merged head, with the same single-query protocol (20:55–21:14Z). Active 4x QPF was verified at 20:54:58Z, 21:02:56Z and 21:14:09Z.

| Query | Run | Library | Warm-up | Timed runs | Median | Redis round trips (worker-seconds) |
|---|---|---|---|---|---|---|
| Q5 | 1 | main | 36.36 s | 31.76 / 31.72 / 31.66 s | 31.72 s | 495.0 |
| | 2 | merged | 26.51 s | 26.22 / 26.12 / 26.22 s | **26.22 s** | 407.3 |
| | 3 | merged | 26.22 s | 26.29 / 26.47 / 26.24 s | **26.29 s** | 402.5 |
| | 4 | main | 31.73 s | 31.85 / 31.86 / 31.93 s | 31.86 s | 408.4 |
| Q2 | 1 | main | 42.02 s | 41.89 / 41.88 / 41.80 s | 41.88 s | 39.7 |
| | 2 | merged | 41.97 s | 41.74 / 41.56 / 41.68 s | 41.68 s | 39.6 |
| | 3 | merged | 41.57 s | 41.77 / 41.73 / 41.66 s | 41.73 s | 39.1 |
| | 4 | main | 41.49 s | 41.24 / 41.48 / 41.51 s | 41.48 s | 39.1 |

All runs validated.
- **Q5** read 1,580,719 rows in 4,692 chunks with each build; the merged head sent 123–126 more Redis commands.
- **Q2** read 925,162 rows with each build, with the same commands to within 9 (959,046–959,055).

**Flex integration suite at the merge,** on a new test database set up as [below](#unit-and-integration-tests) (21:14–21:17Z): 81 tests passed, 14 skipped and 1 failed.
- The failure was `TestSQLFlexSnowflakeFactPrefetch`, which #825 added to main. It identifies the prefetched fact's demand as an FT.SEARCH of at least 100 union terms. Main reads that 1,000-key demand in batches of about 250 terms; the rule reads it in batches of 31–32. So the test found no fact union and reported "command 0".
- `245942e3` makes the test look for at least half of `flexUnionBatchTerms` terms, as `TestSQLFlexKeyUnionBatches` does. Its ordering assertion is unchanged ([spec](spec.md#tests)).
- At `245942e3`, on another new test database (21:19–21:23Z): **82 passed, 14 skipped, 0 failed.** These are the 66 tests that passed at the change, plus 16 that came with main, including `TestSQLFlexSnowflakeFactPrefetch`. The 14 skips are the same as at the change.
- Both test databases were deleted afterwards (21:17:29Z and 21:23:10Z), and no timing ran during either test run.

## After merging main again

Main then moved to `5984f285`. Its TAG key mirrors ([#834](https://github.com/redis/redis-adbc-driver/pull/834)) changed the same batching code, so the merge (`46263cec`) conflicted in `go/flex_union_batches.go` and in the prefetch test's hook. #838, which changes only tests, merged cleanly (`7a874a21`).

**A regression from the first merge.** Main's keyed semi-join build ([#818](https://github.com/redis/redis-adbc-driver/pull/818), TPC-H Q21) reads its keys in batches of `flexKeyedChunkKeys = flexUnionBatchTerms`, 256 point terms, the size its costs were measured with. The first merge, `e0853702`, kept that line while this change made `flexUnionBatchTerms` the 32-range floor, so it read 32-key batches. No test or timing here covered it: the merged Flex integration suite passed, and Q21 was not timed.
- **Fail-first:** `TestFlexKeyedChunkKeysIsTheMeasuredBatch`, run on the PR head before this merge (`d1c34bb8`), fails: "keyed builds read 32 keys per batch and range unions at most 32 per batch, want 256".
- **Fix:** `flexUnionBatchTerms` is 256 again, with main's meaning, the most ranges a batch holds. The rule's floor is now `flexUnionMinBatchTerms` (32). Main's other users of the name, `snapshotQueryFits` and its tests, keep their meaning too.
- With the fix, the keyed build sends main's commands, so Q21 was not timed.

**Resolution** ([spec](spec.md#tag-key-mirror-unions)):
- NUMERIC range unions use `flexUnionBatchSize` with even batches, as validated above.
- TAG key mirror unions keep main's batch size, chunking and over-limit sizing.
- `TestFlexTagUnionBatches`' 600-range NUMERIC case now expects 19 batches.
- The prefetch hook keeps main's TAG detection, and the rule's floor for NUMERIC unions.

**Checks at `7a874a21`:**
- The unit-only suite, `gofmt -l` and `go vet ./...` pass, including `TestFlexTagUnionBatches`, `TestSnapshotQueryFits`, `TestFlexKeyDemandUsesTagMirror` and the new keyed test.
- **Q5 and Q2, ABBA,** main `5984f285` against `7a874a21`, with the same single-query protocol (01:42–02:03Z on 2026-12-05). Active 4x QPF was verified at 01:42:33Z, 01:50:27Z and 02:02:59Z.

| Query | Run | Library | Warm-up | Timed runs | Median | Redis round trips (worker-seconds) |
|---|---|---|---|---|---|---|
| Q5 | 1 | main | 31.77 s | 31.68 / 31.72 / 31.66 s | 31.68 s | 401.2 |
| | 2 | merged | 26.42 s | 26.41 / 26.33 / 26.25 s | **26.33 s** | 403.4 |
| | 3 | merged | 26.37 s | 26.47 / 26.32 / 26.43 s | **26.43 s** | 401.4 |
| | 4 | main | 32.07 s | 31.94 / 31.82 / 31.74 s | 31.82 s | 404.4 |
| Q2 | 1 | main | 46.73 s | 46.47 / 46.39 / 46.56 s | 46.47 s | 64.7 |
| | 2 | merged | 46.84 s | 46.54 / 46.78 / 46.61 s | 46.61 s | 64.5 |
| | 3 | merged | 46.85 s | 46.61 / 46.67 / 46.61 s | 46.61 s | 64.5 |
| | 4 | main | 46.82 s | 46.70 / 46.63 / 46.59 s | 46.63 s | 64.6 |

  - All runs validated, with the same rows read as before: Q5 1,580,719 in 4,692 chunks, Q2 925,162.
  - The merged head sent 123 more commands for Q5. Q2's commands were equal to within 30 (964,508–964,538).
  - Q2 took about 5 s longer with both builds than at `ad721b72` (41.5 s), with 5,470 more commands and 25 more worker-seconds of round trips. That came with main's changes since `ad721b72` and was not investigated here. It was later traced to [#833](https://github.com/redis/redis-adbc-driver/pull/833)'s join-reader windows, counted once per correlated run ([record](../flex-correlated-window-counts/validation.md)).
- **Flex integration suite** at `7a874a21`, on another new test database (02:03–02:07Z): 88 passed, 14 skipped (the same skips) and 1 failed.
  - Every test that passed at `245942e3` passed again.
  - The failure was `TestSQLFlexTagKeyMirror`, from #834: "got … `decimal(38, 0)`, want … `decimal256(76, 0)`". #832 ([#823](https://github.com/redis/redis-adbc-driver/issues/823)) changed `SUM(bigint)`'s declared type to `decimal(38, 0)` before #834 merged, and that test still expects the earlier type.
  - Run alone on a third new test database (02:07–02:09Z), it failed the same way at main `5984f285` and at `7a874a21`. It is a main failure, outside this change, and reported to #834's workstream.
- All three test databases were deleted afterwards (02:06:42Z and 02:08:36Z for the last two), and no timing ran during any test run.

## Unit and integration tests

- **Fail-first:** each changed or new batch-count test fails with batches fixed at 32 (the first version) or at 256 (main's size), and passes with the rule:
  - at 32: two unions give 19 batches instead of 3, and SSB Q3.1's 350 ranges give 11 instead of 5;
  - at 256: 600 terms give 3 batches instead of 19, 1,200 terms 5 FT.SEARCH calls instead of 38, and Q3.1 3 batches instead of 5.
- **No Redis:** `TestFlexUnionBatchesSplitsOnlyExactKeyUnions`, `TestFlexUnionBatchesForSplitsOverResultLimit` and `TestCompleteSnapshotSearchBatchesMatchOneQuery` (see the [spec](spec.md#tests)).
- **Unit-only suite:** `cd go && env -u REDIS_URI -u REDIS_FLEX_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...` passes. `gofmt -l` and `go vet` report nothing.
- **Flex SQL integration suite:** `go test -count=1 -p 1 -run 'TestSQLFlex|TestFlex' .` at the change passes: 66 tests in 148.9 s, including `TestSQLFlexKeyUnionBatches`, `TestSQLFlexStarSplitsCandidatesOverResultLimit` and `TestSQLFlexSnowflakeSharedCandidates`. 14 tests skip, because they need fixtures this run did not set:
  - a disposable snapshot database (`REDIS_SNAPSHOT_URI`): 9 tests;
  - caller-owned restart or failover containers: 2;
  - `REDIS_FLEX_EXPECT_SEARCH_CAP`, `REDIS_FLEX_BENCH_DIR` or `REDIS_FLEX_COLD_PROFILE_DIR`: 1 each.

  A first run set only `REDIS_FLEX_URI`; the SQL Flex tests then skip, since they also need `REDIS_URI` (24 skips). The run above set both to the test database.
- **Fixture for the integration run:** a separate, newly created test database on this host's cluster, never the TPC-H database, deleted afterwards (20:46:21–20:48:59Z):
  - Redis Software 8.8.0, Flex v2 with Search on disk (bigstore v2, `search_on_bigstore`), 1 shard, 1 GiB with 256 MiB in RAM, `noeviction`, TLS;
  - active 4x QPF set and verified through the management API before the tests;
  - tests run from a Linux container in the server's network namespace;
  - no timing ran during the tests.

## Deployment

The `tpch-q5` workstream host of the EC2 TPC-H SF1 fleet:
- **Server:** Redis Software 8.8.0 Flex (bigstore v2, Search on disk), one database holding only TPC-H SF1.
  - 1 shard, 8 GiB RAM tier of 64 GiB, `noeviction`, TLS, AOF every second.
  - Search disk settings 8% / 2% / 3 MiB; `search-max-search-results` at its default, 1,000,000.
  - Active 4x QPF verified through the management API (6 Search workers, `mnp`, 32 connections) before and after every timed series: 18:02Z, 18:09Z, 18:10Z, 18:35Z, 19:01Z, 19:07Z, 19:19Z, 19:22Z, 19:29Z, 19:30Z, 19:38Z, 19:50Z, 20:16Z, 20:40Z, 20:54Z, 21:02Z and 21:14Z, and on 2026-12-05 at 01:42Z, 01:50Z and 02:02Z.
- **Host:** EC2 `m7gd.4xlarge` (16 vCPUs, Graviton3), Ubuntu 24.04, Docker 29. Docker and the Flex flash path on the NVMe instance store.
- **Client:** a 4-CPU / 8 GiB Linux container in the server's network namespace (Linux host, no published port; TLS to localhost), DuckDB 2.0.1, 60 s statement deadline. Each run in a fresh client.
- **Driver:** `adbc.redis.flex` at its default, `auto`, which chose Flex mode; Flex default workers (grant 32); managed tables.
- **Libraries,** Linux ARM64, built on the host with `make build` and the version linker flag:
  - main `42ef6b47` (`v0.0.32-132-g42ef6b47`): `d320e095…`;
  - the first version, `00accef7` (`v0.0.32-136-g00accef7`): `307f18ce…`;
  - the change, `c300b62e` (`v0.0.32-136-gc300b62e`): `f2919126…`;
  - new main `ad721b72` (`v0.0.32-170-gad721b72`): `915c63a6…`;
  - the merged head, `e0853702` (`v0.0.32-173-ge0853702`): `45f3eb17…`;
  - main `5984f285` (`v0.0.32-209-g5984f285`): `66a0a17f…`;
  - the final head, `7a874a21` (`v0.0.32-216-g7a874a21`): `6e83b599…`.
- **Data:** TPC-H SF1 (8,661,245 rows), loaded by the fleet's coordinator with the harness at main `42ef6b47`, as managed tables; the compaction gate passed at each label's setup.
  - **Operator-approved rewrite:** `lineitem`'s index was still uncompacted after its first disk GC cycle, so the coordinator rewrote one field (`l_orderkey`) of its 20,000 lowest-row-ID rows with their own bytes, as approved by the user ([#809](https://github.com/redis/redis-adbc-driver/issues/809)), at 17:24Z. Every row read back unchanged, and a second GC cycle compacted the index; the gate passed at 17:29Z (`gc_total_cycles` 2 in every record here). The rewrite is outside the harness protocol; see [ec2-flex-suites](../ec2-flex-suites/validation.md#rewrite-before-pass-3).

## Not covered

- **Other profiles:** the harness protocol ran only on this host. SSB and TPC-DS were not rerun; SSB SF1 Q3.1's `lineorder` read now uses 5 batches instead of 4 (see the [spec](spec.md#where-it-applies)).
- **Q9** still times out on this host: its union costs about 280 s of Search work here, against 14 s on the clean load.
- **Search's cost on the rewritten indexes,** 3–19× the clean load's for `lineitem` unions on both rewritten hosts, and its skew by key value (18 to 122 µs per matched row on one NUMERIC field), were measured, not explained.
- **Q7's `orders` union** is 0.4 s faster in batches of 32 than in the rule's 48; the rule keeps main's cost.
- **Unions under 512 ranges within the limit** stay one query; splitting them was not measured.
- **Row reads:** the shard's main thread bounds the candidate row phase. Fewer, larger commands were not tried.
