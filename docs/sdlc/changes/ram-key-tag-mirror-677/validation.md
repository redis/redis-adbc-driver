# Validation

2026-12-08, on `main` `6061abd3`; see [intent](intent.md) and [spec](spec.md).

## Environment

- **Host:** a dedicated EC2 m6id.4xlarge (amd64, 16 vCPUs, 61 GiB, Ubuntu 24.04.5, kernel 7.0.0-1021-aws, Docker 29.1.3) in us-west-2, with its container stores on the NVMe.
- **Server:** the default fixture (`make -C go redis-up`): `redislabs/redis:latest` `sha256:679d117a…` (built 2026-11-18), Redis Software 8.2.6-58, Redis 8.8.0, RAM (no Flex), 3 shards, `noeviction`, persistence disabled, TLS, 4x QPF active and verified, 6 Search workers, `sched_policy` `mnp`, 32 proxy connections. The database was raised to 8 GiB through the management API before loading.
- **Client:** Python 3.12, pyarrow 26.0.1 and adbc-driver-manager 1.13.0, run in the server container's Linux network namespace (TLS to `localhost:12000`, no published port), pinned to CPUs 12–15.
- **Builds** (`make build`): `main` reports `v0.0.34-main.6061abd3`. The prototype `v0.0.34-issue677ram.1` loaded the mirrored tables and ran the load, memory and write cases; its index creation is the final change's. `v0.0.34-issue677ram.2` adds the `unionAlternatives` fix and ran the final query cases. Its non-test Go files differ from this change's only in comments.
- **Data:** `orders(id BIGINT, cust BIGINT, amount BIGINT NOINDEX, note VARCHAR NOINDEX)` with 1,000,000 rows (`cust = (id-1) % 250000 + 1`, 4 orders per customer), and `customers(cid BIGINT, region INTEGER, name VARCHAR NOINDEX)` with 250,000 rows (`region = cid % 100`), loaded as managed tables by Arrow append. `_n` tables were loaded by `main` (no mirror) and `_m` tables by the change (mirrors on `id`, `cust`, `cid` and `region`). When queried, each orders table had three segment indexes (800,000, 100,000 and 100,000 documents, the first a compaction output), and each customers table three (100,000, 100,000 and 50,000).

Only transactional (OLTP) cases were run on RAM: key lookups, IN lists, semi-joins and single-row writes. Every query result was fully fetched and checked against the data's definition.

## Key-union reads

One warm-up, then five timed runs per case, in the order `main`, change, change, `main` on the mirrored `_m` tables. The last column ran the change on the unmirrored `_n` tables. Each trial uses its own random keys, the same in every build.

| case | rows | `main` medians | change medians | change on `_n` | change vs `main` |
|---|---:|---:|---:|---:|---:|
| `id IN` 10 keys | 10 | 15.10, 15.16 ms | 13.91, 13.83 ms | 15.75 ms | −8% |
| `id IN` 100 keys | 100 | 11.45, 11.54 ms | 7.60, 7.78 ms | 11.32 ms | −33% |
| `id IN` 1,000 keys | 1,000 | 126.45, 125.59 ms | 66.19, 65.68 ms | 127.51 ms | −48% |
| `cust IN` 10 keys | 40 | 18.20, 17.82 ms | 14.92, 14.82 ms | 18.21 ms | −17% |
| `cust IN` 100 keys | 400 | 37.62, 37.66 ms | 13.25, 13.54 ms | 37.10 ms | −64% |
| `cust IN` 1,000 keys | 4,000 | 363.12, 364.14 ms | 111.04, 113.63 ms | 360.63 ms | −69% |
| semi-join, 250 customers | 1,000 | 96.89, 97.79 ms | 33.92, 35.12 ms | 96.82 ms | −65% |
| `id BETWEEN` range, 1,000 rows (control) | 1 | 4.96, 5.41 ms | 5.10, 5.09 ms | 5.44 ms | −2% |
| 200 point reads `id = k` (control) | 200 | 12.62, 12.23 ms | 12.71, 12.36 ms | 12.22 ms | +1% |

The semi-join is `cust IN (SELECT cid FROM customers WHERE region = r AND cid <= 25000)`. Execution diagnostics of the first timed run show `@__adbc_ktag_id:{…}` and `@__adbc_ktag_cust:{…}` unions for the change on `_m`, and NUMERIC unions for `main` and for the change on `_n`. Both builds sent the same number of Redis commands for each case (for example 1,044 and 1,045 for `id IN` 1,000 keys).

**The `unionAlternatives` fix.** With the prototype (`issue677ram.1`), `id IN` 100 keys took 16.45 and 16.07 ms against `main`'s 10.16 and 10.23 ms. It sent 161 Redis commands instead of 137 and wrote 55,850 bytes instead of 36,978. The HMGET reads were the same (104 in 9 pipelines). `unionAlternatives` counted only `" | "`, so the mirror union `{a|b|…}` had no alternatives and was read in row-ID windows. The NUMERIC union of 100 terms got #631's complete read. With the fix, the change sent 137 commands and took 7.6–7.8 ms. The prototype's other cases were also slower than with the fix: `id IN` 1,000 keys 88.5–90.5 ms, `cust IN` 1,000 keys 152 ms.

**Cases the mirror doesn't reach,** prototype round, medians of `main` and the change:
- `id IN` 4,000 keys took 6.0–6.4 s in every build. It is over the 1,000-value limit, so the table is scanned (`*`, about 1,004,000 commands).
- `orders JOIN customers` with 100 and 1,000 `o.id` keys took 0.86–0.92 s and 11.6–11.9 s. The plan was a streaming snowflake join that read all 250,000 customers as its dimension, without key lookups. The change on `_n` took 16.8 s once at 1,000 keys.
- The semi-join over one `region` (2,500 customers) took 5.5–5.8 s. It is over the limit, so `orders` is scanned.

## Search union cost

`FT.SEARCH … NOCONTENT LIMIT 0 0 DIALECT 2` on the largest `orders_m` index (800,000 documents, compacted): NUMERIC union versus mirror TAG union of the same random keys, one warm-up and five runs each, median. Both forms counted the same documents in every run.

| column | keys | NUMERIC | TAG |
|---|---:|---:|---:|
| `id` (unique) | 100 | 3.92 ms | 0.64 ms |
| `id` | 1,000 | 33.37 ms | 2.34 ms |
| `id` | 4,000 | 134.51 ms | 8.34 ms |
| `cust` (4 rows per key) | 100 | 10.66 ms | 0.68 ms |
| `cust` | 1,000 | 101.53 ms | 3.11 ms |
| `cust` | 4,000 | 407.60 ms | 10.94 ms |

## Load, memory and writes

Four fresh table pairs, each loaded in one Arrow append (one segment, no compaction), in the order `main`, change, change, `main`. `FT.INFO` `total_index_memory_sz_mb` after loading:

| table | `main` load | change load | `main` index | change index |
|---|---:|---:|---:|---:|
| orders (1,000,000 rows) | 32.2, 32.8 s | 36.9, 35.0 s | 301.7 MB | 449.3 MB |
| customers (250,000 rows) | 7.5, 7.7 s | 8.1, 8.1 s | 75.1 MB | 104.4 MB |

The mirrors added 147.6 MiB to orders' index (+49%; `inverted_sz_mb` 16.6 → 125.1, `tag_overhead_sz_mb` 0 → 39.1) and 29.3 MiB to customers' (+39%), and the loads took 10.7% and 6.7% longer. That is about 123 bytes per distinct mirrored value in both tables: orders' mirrors hold 1,250,000 distinct values, customers' 250,100. All six table pairs, indexes included, occupied 6,688 MiB of `used_memory` together.

An earlier load in ten 100,000-row appends took 57.4 s for `orders_n` (`main`, first) and 144.8 s for `orders_m` (change, second). Both loads started background compaction (each table later had an 800,000-row compaction output), which that run didn't separate from loading, so the pair is not used as a cost measurement.

Single-row writes, 200 each on the fresh tables, in the same ABBA order:

| statement | `main` median (p95) | change median (p95) |
|---|---:|---:|
| `INSERT` one row | 11.64 ms (62.6), 11.19 ms (62.4) | 11.60 ms (63.4), 12.48 ms (61.2) |
| `UPDATE … SET note = … WHERE id = k` | 34.61 ms (53.5), 34.39 ms (55.8) | 34.97 ms (54.2), 35.37 ms (54.8) |

## Unit checks

- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...` passed. Integration tests skip without `REDIS_URI`. `gofmt -l` printed nothing and `go vet .` reported nothing.
- New: `TestUnionAlternativesCountsTagMirrors`. Updated: `TestKeyTagMirrorFieldBudget`, `TestFlexPlainSchema`, `TestKeyTagAttrEligibility`, `TestKeyTagIndexedRequiresEverySegment` and `TestKeyUnionQueryUsesTagMirror`.

## Software suite

CI's default layout on the same host, after the timings: four snapshot shards (`REDIS_SNAPSHOT_URI` set, retained-control persistence `guaranteed`), then three ordinary shards, each with its own fresh `make redis-up` fixture, Compose project, ports and `TMPDIR`, run by `scripts/ci_go_suites.py run`. The client ran on the host and reached each fixture through its localhost Docker published port.

**First run** (the measured change with the test updates, before the fix below; 2026-12-08 17:25–17:47 UTC): every shard failed, with 46 distinct tests. 41 failed with `failed to read the search index attributes: SEARCH_INDEX_NOT_FOUND Index not found: adbc_snapshot17_{meta}_…_working`. They are DML with a join or a match: `MERGE`, `UPDATE … FROM`, `DELETE … USING`, `RETURNING` and correlated DML. `keyTagIndexed` read FT.INFO of the statement's own private output segment, which has no index before sealing. Three more had the same cause without that message: the two truncate/drop race tests (`native race never ran`, because their `UPDATE … FROM` and `MERGE` failed first), and `TestSQLErrorStates`, whose `MERGE` gave I/O instead of 22P02. The other two pinned unmirrored layouts: `TestSQLAlterType` (attribute lists) and `TestSQLAlterLeftoverAttribute` (5 attributes instead of 7).

Fix: `keyTagIndexed` skips statement-owned segments (see [spec](spec.md)), and the two ALTER tests expect the mirrors.

**Targeted rerun** (17:54 UTC; one fresh snapshot fixture): the 46 failed tests plus `TestSQLRowValuePushdown`. 46 of 47 passed. `TestSQLAlterLeftoverAttribute` still failed: `pinned source index changed`, because the test pinned 3 attributes on the source index, which now also has `id`'s mirror. Fix: the test expects 4 (test-only).

**Full rerun** (2026-12-08 17:59–18:19 UTC): the same 4+3 layout on merge `e9bb782c` of the change and `main` `b3157cec`. All seven shards exited 0, and every report was complete.

| suite | tests selected | pass | skip | fail |
|---|---:|---:|---:|---:|
| snapshot (4 shards) | 1,001 | 892 | 109 | 0 |
| ordinary (3 shards) | 2,288 | 1,821 | 467 | 0 |

The counts are top-level tests from the `ci_go_suites.py` reports. Every skip is an environment gate, not a failure:
- Ordinary shards skip the tests that need `REDIS_SNAPSHOT_URI`, which the snapshot shards run.
- Both suites skip the tests that need `REDIS_SNAPSHOT_CLUSTER_URI` (Cluster API), `REDIS_FLEX_URI` or the Software API reader-lease gate.
- Both suites also skip opt-in profiles and timed diagnostics.

## Not run

- The Flex `REDIS_URI` suite. On Flex only comments changed: `keyTagIndexed` dropped conditions that Flex always met (Flex mode, plain index), and Flex candidate reads don't use `unionAlternatives`.
- The OSS Cluster API shards, which CI runs nightly.
- Analytical workloads on RAM (out of scope), more shards, and keys beyond ±2^53 against a live server.
