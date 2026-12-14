# Validation

2026-12-04 (UTC). Base: main `83405912`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.**
- **SSB SF1 Q3.1 on Software Flex** meets [#801](https://github.com/redis/redis-adbc-driver/issues/801)'s criterion on the issue's EC2 profile. In two fresh clients, the warm-up and all three timed runs validated against DuckDB. Medians: **21.75 s and 21.67 s**. Main timed out in its warm-up both times.
- **Rows read:** the reader reads 1,235,651 `lineorder` candidates in 4,793 chunks, instead of all 6,001,171 rows in 23,443 directory chunks.
- **Whole SSB SF1 suite:** with the change, all 13 queries validated; with main, Q3.1 and Q4.1 timed out. Q4.1 also read split candidates (1,223,342 rows, median 15.89 s). Every other query read the same rows with the same plan, and none was slower beyond 0.1 s.

## Unit and integration tests

- **Fail-first:** each new unit test failed without its part of the change, and passed with it:
  - the split budget in `flexReaderPlan` (without it, the reader reads all 4,097 fixture rows);
  - the `flexSharedFor` budget after a refusal (without it, a skewed union's batches are read twice);
  - `flexUnionBatchesFor`'s split over the limit, with per-batch LIMIT;
  - the over-limit refusal of a skewed batch.
- **No Redis:**
  - `TestFlexSharedSplitFor`: `lineorder` at SF1 gets 2,000,000 rows, 3M rows get 1.5M, and 2M rows keep 1,000,000. A query without a key union, and a table of unknown size, keep `flexSharedFor`. 1.23M candidates are admitted under the split budget and refused by `flexSharedFor`.
  - `TestFlexUnionBatchesForSplitsOverResultLimit`, `TestCompleteSnapshotSearchSplitsOverResultLimit` and `TestParallelStarFlexSplitsCandidatesOverResultLimit` (see the [spec](spec.md#tests)).
- **Unit-only suite:** `cd go && env -u REDIS_URI -u REDIS_FLEX_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...` passes. `gofmt -l` and `go vet` report nothing.
- **Flex integration, `TestSQLFlexStarSplitsCandidatesOverResultLimit`:**
  - ASIA's 1,400 candidates are read as batches that hold each ASIA key once, with no evaluation of the whole demand. The plan reads `complete_flex_candidates`.
  - EUROPE's skewed batch exceeds the scaled limit. The whole demand is then counted once, the batches are not read again, and the reader reads exact-directory ranges.
  - Both results match the rows computed in Go.
  - Fail-first on this fixture: with the first version's retry (below) disabled, ASIA read exact-directory ranges after one 100-key evaluation, as in #801. Without the `flexSharedFor` budget after a refusal, EUROPE read supplier 3's batch twice.
- **Flex SQL integration suite:** `-run 'TestSQLFlex|TestFlex'` passes with the final library code: 66 tests in 86.5 s. The split test's checks were tightened afterwards (no whole evaluation, one count, no repeated batch), and it passed again on its own. 14 tests skip, because they need fixtures this run did not set:
  - a disposable snapshot database (`REDIS_SNAPSHOT_URI`): 9 tests;
  - caller-owned restart or failover containers: 2;
  - `REDIS_FLEX_EXPECT_SEARCH_CAP`, `REDIS_FLEX_BENCH_DIR` or `REDIS_FLEX_COLD_PROFILE_DIR`: 1 each.
- **Fixture for the integration runs:** the dedicated local Flex test database, `adbc-flex-test`:
  - Redis Software 8.8.0, Flex v2 with Search on disk;
  - active 4x QPF verified through the management API before and after the runs, at 02:26Z and 03:12Z (6 Search workers, `mnp`, 32 connections);
  - run from a Linux container in the server's network namespace on a macOS host.

## Deployment

#801's profile, on a new EC2 host:
- **Server:** Redis Software 8.8.0 Flex (bigstore v2, Search on disk), in a newly created database that held only this suite.
  - 1 shard, 8 GiB RAM tier of 64 GiB, `noeviction`, TLS, AOF every second.
  - Search disk settings 8% / 2% / 3 MiB, set and verified at 02:04:32Z, before the load; `search-max-search-results` at its default, 1,000,000.
  - The run records' `server` block copies a 02:03:46Z management API snapshot, taken before those settings: it shows 60% / 20% / 3 MiB.
  - Active 4x QPF verified through the management API before and after each round (6 Search workers, `mnp`, 32 connections): 02:34Z, 02:42Z, 02:51Z and 03:09Z.
- **Host:** EC2 `m7gd.4xlarge` (16 vCPUs, Graviton3) in `us-west-2`, Ubuntu 24.04.5, Docker 29.1.3. Docker and the Flex flash path were on the NVMe instance store. The server container had a 20 GiB limit.
- **Client:** a 4-CPU / 8 GiB Linux container in the server's network namespace (Linux host, no published port), DuckDB 2.0.1, 60 s statement deadline. Each label and query ran in a fresh client.
- **Driver:** `adbc.redis.flex` at its default, `auto`, which chose Flex mode; Flex default workers (grant 32); managed tables.
- **Libraries,** Linux ARM64 from `go/build-linux.sh`:
  - main `83405912`: `8c057cce…`;
  - main with the first version of this change: `ad820f52…`;
  - main with the final change (library patch `22fda3b8…`): `d3fe3f97…`.

  The final code differs from that patch only in comments and tests, which are not part of the library: their non-comment lines are identical.
- **Data:** SSB SF1, loaded at 02:04–02:19Z with main's library (`lineorder` in 868 s) and count-validated at each label's setup.
  - The compaction gate waited 900 s at load and refused: the small-index exemption lacked its evidence file. `part` compacted about 10 minutes after its index was created.
  - With `date_` and `supplier`'s FT.CREATE times from the shard log, each label's setup passed the gate at once: `customer`, `lineorder` and `part` compacted; `date_` (2,556 docs) and `supplier` (2,000) exempt, with content-loading checks passing.

## Q3.1: the first version

The first version kept the first evaluation under `flexSharedFor` and, when that refused the set, fetched it again as batches under the split budget. Fresh clients, ABBA order, each label with its own setup:

| Run | Library | Result | Warm-up | Timed runs | Rows read in the warm-up |
|---|---|---|---|---|---|
| 1 | main | timeout in the warm-up | 60.08 s | – | 1,854,964 |
| 2 | first version | validated | 47.57 s | 45.51 / 45.52 / 45.40 s | 1,235,651 |
| 3 | first version | validated | 45.94 s | 45.55 / 45.30 / 45.42 s | 1,235,651 |
| 4 | main | timeout in the warm-up | 60.05 s | – | 3,349,236 |

- **Main** read exact-directory ranges, all 23,443 chunks, as in #801, at about one Redis command per row.
- **The first version** read candidates: 1,235,651 rows, all matched, in 4,793 chunks with 1,252,822 Redis commands. Its Redis round trips took 352 worker-seconds of 32 workers' 47.6 s, so most of the time was not row reads.

## Q3.1's Search costs

Timed directly with redis-py on the same host, with the driver's arguments (`NOCONTENT LIMIT 0 n TIMEOUT 0 DIALECT 2`). The demand is 72 date ranges and 350 ASIA supplier ranges, from the DuckDB source:

| Query | Time |
|---|---|
| Whole demand, `LIMIT 0 0` | 19.44 s, then 19.51 s; 1,226,959 results |
| Whole demand, `LIMIT 0 1000000` | 22.93 s, 1,000,000 keys returned |
| 3 batches of supplier ranges, at once | 12.99 s wall (409,584 + 382,828 + 434,547 keys) |

The first version's refused whole fetch was about half of Q3.1's time. Within the limit, parallel batches were no slower than one query:

| Demand | Results | One query | 3 batches | 4 batches |
|---|---:|---|---|---|
| Q3.2's (71 supplier ranges) | 208,374 | 7.96 s, 7.91 s | 5.93 s | 5.55 s |
| Q3.3's (19 supplier ranges) | 51,893 | 5.22 s, 5.14 s | 4.88 s | 4.99 s |
| AMERICA suppliers, 84 months | 1,134,371 | 22.81 s, 22.42 s | 12.66 s | 11.19 s |

So the final change reads a large table's splittable set as batches from the start.

## Q3.1: the final change

Two fresh clients, each with its own setup:

| Run | Result | Warm-up | Timed runs | Median |
|---|---|---|---|---|
| 5 | validated | 21.69 s | 21.75 / 21.60 / 21.86 s | **21.75 s** |
| 6 | validated | 21.58 s | 21.82 / 21.67 / 21.66 s | **21.67 s** |

- **Plan:** `parallel_streaming_star_join` with `complete_flex_candidates`, 4,793 chunks, 32 workers.
- **Warm-up:** 1,235,651 rows read and matched, 1,252,820 Redis commands, 291 worker-seconds of round trips, 253 MB read from the connection (the first version: 387 MB).
- **DuckDB:** 150 rows, median 25 ms.

## Whole SSB SF1 suite

`supervise.py ssb --scale-factor 1 --reuse-loaded`, each query in a fresh process: a warm-up, then three timed runs. The change ran first, on the colder cache, from 02:54:40Z to 03:01:55Z, then main until 03:09:07Z. Each cell is the median and the warm-up's rows read; the plan is the warm-up's.

| Query | main | change | Plan with the change |
|---|---|---|---|
| Q1.1 | 3.40 s, 119,507 | 3.48 s, 119,507 | candidates, 466 chunks |
| Q1.2 | 0.42 s, 4,318 | 0.42 s, 4,318 | candidates, 17 chunks |
| Q1.3 | 0.14 s, 543 | 0.14 s, 543 | candidates, 3 chunks |
| Q2.1 | 17.84 s, 55,392 | 17.86 s, 55,392 | candidates, 175 chunks |
| Q2.2 | 9.64 s, 213,547 | 9.73 s, 213,547 | candidates, 42 chunks |
| Q2.3 | 3.63 s, 4,233 | **1.15 s**, 4,233 | candidates, 5 chunks |
| Q3.1 | timeout, 4,358,644 | **21.72 s**, 1,235,651 | candidates, 4,793 chunks (main: directory, 23,443) |
| Q3.2 | 5.67 s, 12,125 | 5.62 s, 12,125 | candidates, 34 chunks |
| Q3.3 | 8.63 s, 2,907 | **7.05 s**, 2,907 | serial streamed star join |
| Q3.4 | 1.95 s, 316 | **1.61 s**, 316 | serial streamed star join |
| Q4.1 | timeout, 5,532,811 | **15.89 s**, 1,223,342 | candidates, 4,432 chunks (main: directory, 23,443) |
| Q4.2 | 10.03 s, 360,038 | **6.49 s**, 360,038 | candidates, 1,066 chunks |
| Q4.3 | 12.45 s, 17,000 | 12.46 s, 17,000 | candidates, 9 chunks |

- **Q3.1 and Q4.1** exceed the result limit. With main, they read `lineorder`'s directory and timed out. With the change, they read split candidates and validated.
- **Q2.3, Q3.3, Q3.4 and Q4.2** read the same rows with the same plan, and were faster with the change, although main ran on the warmer cache. Their fact filter's first evaluation now runs as parallel batches. Q3.3 and Q3.4 make that evaluation too, in the parallel reader's plan, before taking the serial plan for their few candidates. The probes above found batches no slower, but this suite did not time each step, so the cause is inferred.
- **The other seven** were within 0.1 s of main, with the same rows read and Redis commands within 0.2%.

## Not covered

- **TPC-H and TPC-DS:** not run. Their tables of more than 2,000,000 rows (TPC-H `lineitem`; TPC-DS `store_sales` and `inventory` at SF1) now read splittable demands as batches. The probes above, and the existing 256-term batching evidence, show parallel batches no slower than one query, but no TPC-H or TPC-DS query was measured.
- **Software RAM, Cloud and Redis Community:** this change only affects Flex mode, and was measured only on Software Flex.
- **Skewed unions** over the limit were tested only at the scaled-down limit, in the integration test.

## Cost and cleanup

- **EC2:** one on-demand `m7gd.4xlarge` in `us-west-2`, tagged at creation as company policy requires, from 01:58:34Z to 03:10:48Z (1.20 h). At about $0.85 an hour, that is about $1.03, plus a few cents of root EBS volume and transfer.
- **Cleanup:** the instance was terminated (confirmed at 03:10:48Z), its security group deleted, and no volumes remained. The SSH key was generated for this host only, passed in user-data, and deleted with it; no EC2 key pair was created.
- **Raw records** (`queries.jsonl`, `events.jsonl`, `metadata.json`, scripts, logs) were copied off the host before termination. They are kept outside the repository, as for earlier Flex changes.
