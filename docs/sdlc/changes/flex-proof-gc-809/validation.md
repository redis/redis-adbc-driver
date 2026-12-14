# Validation

2026-12-04 (UTC); see [intent](intent.md), [spec](spec.md), [plan](plan.md). Base main `17573a06`; the measured main build is `42ef6b47`, which has the same Go code.

**Result.**
- **Cause:** the proof's query. A disk GC cycle that ran while proofs were open on a fresh 1.5M-row index merged nothing, counted as completed, and was not followed by another. On 2 of 6 main loads on other hosts, `lineitem`'s first cycle met the proof the same way. Cycles that ran with no query open merged every column family.
- **Fix:** for a fresh Flex output of at least 1,000,000 rows, publication now waits for one more completed GC cycle before the unchanged proof. A fresh TPC-H SF1 load with it published `lineitem` and `orders` compacted by their first cycle, which ran with no query open. The harness compaction gate passed with no outside writes, and the proof stayed exact.
- **Not validated:** TPC-DS `inventory`; its source was not on this host.

## Deployment

- **Host:** the #805 TPC-H EC2 host (`m7gd.4xlarge`), Ubuntu 24.04, Docker 29.1.3, flash on the NVMe instance store. Only this work ran on it; the gate watcher and row rewrites were off throughout.
- **Server:** Redis Software 8.2.6-58, Redis 8.8.0 Flex (bigstore v2, `search_on_bigstore`), RediSearch 8.8.8, 1 shard, 64 GiB with an 8 GiB RAM tier, `noeviction`, TLS, Search disk settings 8% / 2% / 3 MiB.
  - Disk GC: `search-fork-gc-run-interval` 300, `search-fork-gc-clean-threshold` 10000, retry interval 5 (shard `CONFIG GET`).
  - Each load ran on a freshly created database. The management API reported active 4x QPF (6 Search workers, `mnp`, 32 connections) before and after every load.
- **Client:** `adbc-olap-release-client:20261123`, 4 CPUs and 8 GiB, route `--network container:redis-adbc-flex` (the server's Linux network namespace). The harness loads with `adbc_ingest(mode="create")` in 4,096-row batches, `adbc.redis.flex=true`, managed tables.
- **Builds** (Linux ARM64 shared libraries, built on the host with the version linker flag):

  | Label | Source | Library SHA-256 |
  |---|---|---|
  | main | main `42ef6b47` | `d320e09570d6579de805f8e36f8f826b9425026ae8c7e74e4667472fb6ef63e9` |
  | proofloop (test only) | main + repeated proof until a cycle completes | `f21f6a169db36a5777f6d0e15b8ba6e218d1078635717b77bc86a26ee7902ab5` |
  | fix | this branch | `2599d838f2c43e17c151aa1b10a7c92a677455d311aa585335b57715b0f047fb` |

- **Records:** shard log (`Successfully created index`, GC full-compaction lines), each index's disk store `LOG` (`compaction_started` `oldest_snapshot_seqno`, `compaction_finished` input and output records), shard `SLOWLOG` and 1 Hz `CLIENT LIST`, `FT.INFO` after the load. Index names, keys and host identifiers are left out here.

## Main: no overlap, normal compaction

TPC-H SF1 load from 17:04:38.

| Index | Rows | `FT.CREATE` | Population ends | Proof | GC cycles |
|---|---:|---|---|---|---|
| `customer` | 150,000 | 17:04:46 | | | 17:10:14, merged |
| `lineitem` | 6,001,215 | 17:10:53 | about 17:19:32 | 17:19:32.6–17:20:13.2 (40.6 s) | 17:16:15–51 (during population), 17:26:21–17:27:02 |
| `orders` | 1,500,000 | 17:21:28 | | 17:22:24–33 (9.1 s) | 17:28:26–29, merged |

- Every compaction started with no snapshot (`oldest_snapshot_seqno` -1).
- `lineitem`'s first cycle merged the 3.8–4.2M entries per column family written so far (for example 3,828,480 → 40,731). The second merged the rest, because population had added 1.8M documents after the first.
- After the load, `lineitem` had 57,037–222,050 disk keys per NUMERIC field and `orders` 27,778–146,203.
- So on this load main ended compacted: the 40.6 s proof fell between cycles. On #805's hosts the cycle came at the end of population ([issue](https://github.com/redis/redis-adbc-driver/issues/809)).

## Forced overlap: the stuck state

The proofloop build repeats the exact proof back to back after readiness until `gc_stats.total_cycles` advances (at most 7 minutes). It loaded `orders` alone on a fresh database.

- `FT.CREATE` 17:31:15.8, readiness 17:33:06. Proofs then ran back to back, 8.5–9.0 s each, every one exact (1,500,000).
- The only GC cycle ran 17:39:02.8–17:39:09.0, inside the proofs at 17:38:57.7–17:39:06.7 and 17:39:06.7–17:39:11.6.
- Every column family's compaction started with `oldest_snapshot_seqno` 16500000 and wrote as many records as it read: 1,500,000 in, 1,500,000 out, NUMERIC and TAG alike.
- `FT.INFO` then showed `total_cycles` 1 and `disk_num_keys` 1,500,000 on every NUMERIC field, the #805 signature.
- No later cycle had run 15 minutes after it (polled once a second until 17:54).

## Six query hosts: the same race on main

Six other hosts of the #805 fleet loaded TPC-H SF1 the same way the same day (main `42ef6b47`, fresh database, same settings). On 2 of them `lineitem`'s first cycle merged nothing, and on 4 it merged most entries. Their records were read without changing anything on them. The query sessions had since replaced or dropped some indexes, so 4 hosts' disk store logs for the original `lineitem` index were gone. The shard logs and the coordinating session's gate polls remain.

| Host | `FT.CREATE` | First cycle | Load returned | First cycle's NUMERIC compactions | Max NUMERIC disk keys after it |
|---|---|---|---|---|---:|
| q1 | 16:48:16 | 16:56:39–56 | 16:57:49 | 12 of 12 held a snapshot; 6,001,215 in and out each | 6,001,215 |
| q5 | 17:10:34 | 17:18:49–17:19:06 | 17:20:04 | 2 merged (5,952,512 and 5,978,753 in, population still running); the other 10 held a snapshot from 17:18:57.6, 6,001,215 in and out each | 6,001,215 |
| q3q10 | 17:10:31 | 17:18:21–53 | 17:19:31 | log gone | 672,196 |
| q4q18 | 17:10:31 | 17:17:38–17:18:10 | 17:19:22 | log gone | 1,076,249 |
| q9 | 17:10:48 | 17:16:48–17:17:17 | 17:20:07 | log gone | 1,926,628 |
| q21 | 17:11:06 | 17:17:48–17:18:19 | 17:20:29 | log gone | second cycle before the first poll |

- "Load returned" is the next table's `FT.CREATE`. On this host the proof ended 0.3 s before it.
- On q5 the snapshot appears in the first compaction whose input holds all 6,001,215 documents: when population ended, the proof's query opened. Every compaction after that kept every entry.
- On the four merging hosts the cycle ended 38 s to 2 min 50 s before the load returned, inside population. Each later got a second cycle on its own, because rows were indexed after the first.
- The first cycle came 6.0–8.4 minutes after `FT.CREATE`, and population ended about 8.4 minutes after it on q1 and q5. So whether the cycle meets the proof is a race, which main lost on 2 of these 6 hosts and on #805's host.

## Tests

- **Unit** (`go/flex_index_gc_test.go`, no Redis): the wait ends at the first `FT.INFO` with more completed cycles; no wait in RAM mode, below 1,000,000 rows or without `gc_stats`; the 2-minute deadline reserve; cancellation, and an `FT.INFO` error ending the wait after one poll; `gc_stats` parsing from RESP3 and RESP2 replies.
- **Integration** (`TestSnapshotFlexIndexProofFollowsGCCycle`): publishes a staged UPDATE with the row threshold lowered to 1. A client hook advances `total_cycles` in the private index's ready `FT.INFO` replies after four of them. On Flex the proof must come once, after the advanced reply and a readiness recheck; in RAM mode right after readiness. The rows must be the updated ones.
- **Failing first:** with the wait disabled, the integration test failed on Flex: `events [info:0 proof]; want the proof only after a completed cycle and a readiness recheck`. With the fix it passed, as did `TestSnapshotIndexProofPermissionFallback` (both modes).
- These ran on a separate test database (Flex, 1 GiB with a 256 MB RAM tier, verified 4x QPF), created and deleted through the management API, with `REDIS_SNAPSHOT_FLEX=true`. The TPC-H database was not touched.

Commands and outcomes:
- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: passed (integration tests skipped, as expected without Redis).
- `gofmt -l .` printed nothing; `go vet ./...` passed.
- `redis.test -test.count=1 -test.run '^(TestSnapshotFlexIndexProofFollowsGCCycle|TestSnapshotIndexProofPermissionFallback)$'` against the test database: passed. The same binary built with the wait disabled: failed as above.
- RAM-mode integration runs are left to CI.

## Fix: fresh TPC-H SF1 load

Fix library `2599d838…` (build label `v0.0.32-136-g5ac396ee`), fresh database, load from 17:55:05 with the unchanged harness. Nothing else wrote to the database; the gate watcher and row rewrites were off.

- **QPF:** active 4x (6 Search workers, `mnp`, 32 connections) at 17:55:05, before the load.
- **`lineitem`:** `FT.CREATE` 18:01:21. No cycle had run when population ended (about 8.4 minutes later on the other hosts), and the driver waited for the first one, 18:11:09–18:11:38.5. Its compactions read all 6,001,215 documents.
  - Every compaction of that cycle started with no snapshot (`oldest_snapshot_seqno` -1) and merged: each NUMERIC column family went from 6,001,215 records to 111,134–111,136.
  - The proof ran 18:11:40.5–18:11:59.5 (18.9 s, against 40.6 s on the uncompacted index on main), and publication followed.
  - The load took 997.9 s, against 918.9 s on main, so 79 s longer. The proof itself was 22 s shorter.
  - `FT.INFO` afterwards: `total_cycles` 1, 243,804–273,026 disk keys per NUMERIC field.
- **`orders`:** `FT.CREATE` 18:13:07. Population takes about a minute (main's proof started 56 s after `FT.CREATE`), so the driver waited about 7 minutes for the first cycle, 18:20:55–18:21:06.
  - Every compaction started with no snapshot and merged: each NUMERIC column family went from 1,500,000 records to 27,778.
  - The proof started at about 18:21:07 and took 5.2 s, against 9.1 s uncompacted on main.
  - The load took 552.8 s, against 140.2 s on main.
  - `FT.INFO` afterwards: `total_cycles` 1, 27,778–146,203 disk keys per NUMERIC field, the same as main's after its cycle.
- **Smaller tables** (no wait): `customer`, `part`, `partsupp`, `supplier`, `nation`, `region`, as on main.
- **QPF:** active 4x again at 18:22:32, after the load.
- **Every cycle of the load** (customer, lineitem, orders, part, partsupp, supplier): all 60 compactions started with no snapshot, and every NUMERIC column family merged.
- **Compaction gate:** polled every 2 minutes with the gate's own evaluation from 18:24:08. It became ready at 18:32:10, once `part` and `partsupp`, which are below the wait threshold, had their first cycles.
  - The harness gate itself then passed on its first poll at 18:33 (`run.py tpch --load-only --reuse-loaded`). It rechecked all 8 tables' row counts.
  - `lineitem` showed 1 cycle and 273,026 maximum NUMERIC disk keys, `orders` 1 and 146,203, `partsupp` 1 and 71,826, `part` 1 and 14,797, `customer` 1 and 10,299, `supplier` 1 and 408. `nation` and `region` were below the clean threshold.
- **Exactness:** each publication required its unchanged proof to equal the directory count. Every `load_done` reported the source row count, and the harness count check matched again.

## Not established

- TPC-DS `inventory` (11,745,000 rows), the other #805 index: its source was not on this host.
- Outputs below 1,000,000 rows keep the earlier order. Their proofs are short (5.6 s at 800,000 rows here), so an overlap is less likely and leaves a smaller index uncompacted, but it is not ruled out.
- Other Software, Redis or Search versions, more shards, Redis Cloud.

## Upstream

A cycle that merges nothing because a query holds a snapshot still counts as completed, and the server starts no later cycle without new changes. That is server behavior, for the Search team, outside this repository.

## Cost and ownership

The EC2 host belongs to the coordinating session's #805 fleet, which handles its teardown. This work added no cloud resources. The test database was deleted after the tests.
