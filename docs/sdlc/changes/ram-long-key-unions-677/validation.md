# Validation

2026-12-08, on `main` `6ae1cd0a`; see [intent](intent.md), [spec](spec.md)
and [plan](plan.md). Raw results and the harness are in
[benchmarks/long-key-unions](../../../../benchmarks/long-key-unions/README.md).

## Environment

- **Host:** a dedicated EC2 m6id.4xlarge (amd64, 16 vCPUs, 61 GiB, Ubuntu
  24.04, kernel 7.0.0-1021-aws, Docker 29.1.3) in us-west-2, its container
  stores on the NVMe.
- **Server:** the default fixture (`make -C go redis-up`):
  `redislabs/redis:latest` `sha256:679d117a…` (built 2026-11-18), Redis
  Software 8.2.6-58, Redis 8.8.0, RAM (no Flex), 3 shards, `noeviction`,
  persistence and replication disabled, TLS. The management API showed 4x QPF
  active, 6 Search workers, `sched_policy` `mnp` and 32 proxy connections,
  before and after the timings. The database was raised to 8 GiB through the
  management API before loading. `search-max-search-results` was 1,000,000.
- **Client:** Linux (`Linux-7.0.0-1021-aws-x86_64-with-glibc2.39`), Python
  3.12.3, pyarrow 26.0.1 and adbc-driver-manager 1.13.0, run in the server
  container's network namespace (TLS to `localhost:12000`, no Docker
  published port), pinned to CPUs 12–15. Every record carries this route.
- **Builds** (`make build`): `main` `6ae1cd0a` reports `v0.0.34-main-6ae1cd0a`;
  the change, rebased onto it, `v0.0.34-issue677long.5`. Its non-test Go files
  differ from this change's only in comments. `v0.0.34-issue677long.5-nocount`
  is that tree with `longUnionFits` returning before its count. The
  calibration used earlier prototypes on #900's head `44e3c8d6`
  (`v0.0.34-main.44e3c8d6` and `issue677long.1`–`.3`, see below).
- **Data:** `orders(id BIGINT, cust BIGINT, amount BIGINT NOINDEX, note VARCHAR
  NOINDEX)` with 1,000,000 rows (`cust = (id-1) % 250000 + 1`, 4 rows per
  customer), loaded in ten Arrow appends and left to settle: three segment
  indexes of 800,000 (a compaction output), 100,000 and 100,000 documents.
  `orders_s` has the same columns and 100,000 rows in one segment. Both were
  loaded by #900's build, so `id` and `cust` have TAG key mirrors.

Only transactional (OLTP) cases were run on RAM: `IN` lists over keys. Every
query result was fully fetched and checked against the data's definition.

## `main` against the change

`SELECT id, amount FROM <table> WHERE id IN (<n keys>)`: one warm-up, then
five timed runs per size, in the order `main`, change, change, `main`. Each
trial has its own random keys, the same in every build.

| table | keys | `main` medians | change medians | change vs `main` |
|---|---:|---:|---:|---:|
| `orders` (1,000,000 rows) | 1,000 | 66.2, 64.6 ms | 26.4, 26.2 ms | −60% |
| `orders` | 2,000 | 6,006, 5,773 ms | 49.7, 48.0 ms | 120× faster |
| `orders` | 4,000 | 6,555, 6,248 ms | 107.8, 98.9 ms | 62× |
| `orders` | 10,000 | 9,756, 9,489 ms | 273.7, 248.6 ms | 37× |
| `orders_s` (100,000 rows) | 1,000 | 62.5, 60.7 ms | 23.9, 23.9 ms | −61% |
| `orders_s` | 2,000 | 768.6, 756.5 ms | 41.3, 39.8 ms | 19× |
| `orders_s` | 4,000 | 1,260, 1,211 ms | 75.1, 74.5 ms | 16× |
| `orders_s` | 10,000 | 4,454, 4,413 ms | 175.8, 179.6 ms | 25× |

Execution diagnostics: `main` read 1,003,936 (`orders`) and 100,415
(`orders_s`) Redis commands for every list over 1,000 keys, a scan with
query `*`. The change sent a TAG union `@__adbc_ktag_id:{…}` and n + 20 to
120 commands. At 1,000 keys both builds sent the same union and 1,044
(1,028) commands; the change's 38–40 ms gain there is binding, the
`checkRecords` fix. `main`'s binding also explains why its scans grow with
the list (about 4 s at 10,000 keys).

## Choosing the limits

**Rows per key.** Calibration with the prototype (`issue677long.2`, one key
per row image up to 131,072, before the cap and the count), three timed runs:

| keys | `orders` | `orders_s` |
|---:|---:|---:|
| 1,000 | 26.6 ms | 20.3 ms |
| 10,000 | 210.0 ms | 160.1 ms |
| 20,000 | 536.0 ms | 339.1 ms |
| 32,768 | 851.2 ms | 550.2 ms |
| 50,000 | 1,469.8 ms | 878.5 ms |
| 65,536 | 2,117.7 ms | |
| 100,000 | 3,922.7 ms | |
| 131,072 | 6,108.7 ms | |

`main`'s scans took 5.78 s (`orders`) and 0.77 s (`orders_s`) at 2,000 keys:
6–8 µs per row image. The union broke even at about 125,000 keys of
1,000,000 rows (8 row images per key) and 45,000 of 100,000 (2). With 8 the
final build's union at the limit took 216.4 ms for 12,500 keys of `orders_s`
(17 µs per key), about a quarter of the scan.

**At most 16,384 keys.** Raw Search counts (`FT.SEARCH … NOCONTENT LIMIT 0 0`)
of a TAG union on the 800,000-document index cost 1.3–1.8 µs per key up to
20,000 keys, then 3.0 µs at 50,000, 4.5 at 100,000 and 5.5 at 131,072. Reads
that split the table into 65,536-row partitions evaluate the union in each.
With the prototype `issue677long.3` (capped at 65,536 keys), other query
shapes over 1,000,000 rows took (one run each, `calibration-shapes.jsonl`):

| shape | 16,384 keys | 32,768 | 65,536 |
|---|---:|---:|---:|
| `COUNT(*)` | 0.42 s | 1.18 s | 3.59 s |
| `ORDER BY amount, id LIMIT 10` (partitioned top-k) | 1.14 s | 3.51 s | 11.55 s |
| `ORDER BY id` | 0.59 s | 1.28 s | 2.96 s |
| `GROUP BY amount % 7` | 0.42 s | 0.94 s | 2.26 s |

The top-k wrote 45.8 MB to Redis at 65,536 keys, about one hundred copies of
the 450 KB union. Without the union (`main`, 2,000 keys) it took 5.4 s.

**Candidates a complete read refuses.** With `issue677long.2`, `cust IN`
65,536 keys (262,144 rows, over the complete read's 131,072) was read in
row-ID windows that each evaluated the union again, and ran for more than ten
minutes before it was stopped. `issue677long.3` read such a source whole
instead: 13.0 s, against `main`'s 6.2–6.7 s scan, and it would have had to
keep every other pushed term. `longUnionFits` counts at planning instead.
Within the cap, a union exceeds the read only above 8 rows per key on
average; the `candidate count` subtest covers that path.

## The final build at its limits

Three timed runs each, medians, after the ABBA runs:

| case | rows | change |
|---|---:|---:|
| `orders` `id IN` 12,500 keys | 12,500 | 331.0 ms |
| `orders` `id IN` 16,384 keys (the cap) | 16,384 | 441.8 ms |
| `orders_s` `id IN` 12,500 keys (its limit) | 12,500 | 216.4 ms |
| `orders` `cust IN` 1,000 keys | 4,000 | 74.6 ms (`main` 111.0 ms) |
| `orders` `cust IN` 4,000 keys | 16,000 | 265.2 ms |
| `orders` `cust IN` 16,384 keys | 65,536 | 1,160.1 ms |
| `orders` `cust IN` 2,000 keys, `main` | 8,000 | 6,733.0 ms |
| `orders` `cust IN` 32,768 keys (over the cap: `main`'s plan) | 131,072 | 6,915.9 ms |

Query shapes over `orders`, one warm-up and one timed run each (`shapes`):

| shape | `main`, 2,000 keys | change, 2,000 | 10,000 | 16,384 |
|---|---:|---:|---:|---:|
| `COUNT(*) … id IN` | 4,996 ms | 39.6 ms | 207.1 ms | 417.7 ms |
| `SUM(amount) … id IN` | 5,273 ms | 39.2 ms | 215.9 ms | 415.7 ms |
| `ORDER BY amount, id LIMIT 10` | 5,373 ms | 75.9 ms | 494.5 ms | 1,087 ms |
| `ORDER BY id` | 14,174 ms | 63.5 ms | 316.8 ms | 599.0 ms |
| `GROUP BY amount % 7` | 5,964 ms | 51.2 ms | 227.5 ms | 409.4 ms |
| `COUNT(*) … cust IN` | 4,822 ms | 70.5 ms | 361.7 ms | 633.0 ms |
| `cust IN … AND id <= 900000 ORDER BY id` | 12,720 ms | 208.8 ms | 952.1 ms | 1,572 ms |

Raw Search count of the 16,384-key union on the 800,000-document index:
29.96 ms (`search.jsonl`).

**The count's cost.** `count-ab.jsonl`: the change against the same tree with
`longUnionFits` returning before its count (`issue677long.5-nocount`), `orders`
`id IN`, five timed runs, in the order change, no count, no count, change.
Only the 800,000-row segment is counted; `orders_s` (100,000 rows) never is.

| keys | change medians | no count medians | difference |
|---:|---:|---:|---:|
| 2,000 | 51.0, 46.9 ms | 44.0, 47.5 ms | +7% |
| 4,000 | 102.1, 98.4 ms | 88.3, 94.3 ms | +9% |
| 10,000 | 266.9, 242.5 ms | 227.9, 226.9 ms | +12% |
| 16,384 | 405.4, 418.4 ms | 377.2, 397.4 ms | +5% |

## Unit checks

- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...` passed. Integration
  tests skip without `REDIS_URI`. `gofmt -l` printed nothing and `go vet .`
  reported nothing.
- `TestCheckRecordsLongOrChain` failed before the `checkRecords` fix (21.7 s
  for 50,000 equalities) and passes after it (0.01 s).

## Software suites

CI's Software layout, on the same host: `scripts/ci_go_suites.py run` with
four snapshot shards in parallel (`REDIS_SNAPSHOT_URI=$REDIS_URI`,
`REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed`), then three ordinary shards,
each in its own copy of the tree, Compose project, ports and `TMPDIR`, on a
fresh default fixture that verified 4x QPF, through `software-setup.sh
--exec`, with `REDIS_PARTITION_SCAN_CAP=2147483648`.

- **First run**, at the change's previous test revision. Snapshot: 894
  passed, 109 skipped, 1 failed. Ordinary: 1,840 passed, 467 skipped, 1
  failed; its shard then stopped before its 4 tests in other packages. Both
  failures were the `candidate count` subtest of
  `TestSQLLongInListTagMirror`, and its expectation was wrong, not the driver.
  Its "no candidates" case used 1,500 consecutive keys past the table, which
  `keyTagUnionQueryRuns` turns into one NUMERIC range. A union of fewer than
  `snapshotUnionCompleteTerms` alternatives is read in row-ID windows, so
  `longUnionFits` pushes it without a count. That case now uses every other
  key, which stays TAG terms, and a new case pins the range as pushed and
  not counted. `TestSQLRowValueScale` ran in ordinary shard 2 and passed
  (10.5 s).
- **Targeted rerun** with the fixed test, `go test -count=1 -p 1 -run
  '^(TestSQLLongInListTagMirror|TestSQLRowValueScale)$' .` on a fresh fixture
  in each mode: both passed (snapshot 2.3 s and 10.2 s, ordinary 2.4 s and
  10.0 s).
- **The two failed shards again** (snapshot 0, ordinary 1) with the fixed
  test, on fresh fixtures, replacing their reports: both exit 0.
  `ci_go_suites.py verify` over the seven reports passed: snapshot 1,004 of
  1,004 tests completed (895 passed, 109 skipped), ordinary 2,312 of 2,312
  (1,845 passed, 467 skipped). Every skip names a fixture or opt-in this
  layout does not set: in the ordinary shards 334 need `REDIS_SNAPSHOT_URI`;
  in both suites 33 need `REDIS_SNAPSHOT_CLUSTER_URI`, 6–9 a Flex database,
  6 the Software API reader-lease model gate, and the rest are profiles,
  subprocess helpers or other opt-in diagnostics.

## Not run

- Flex: long unions keep `maxUnionTerms` there (`keyUnionLimit`), so only
  shared comments changed for it. Analytical workloads are out of scope on
  RAM.
- The OSS Cluster API shards, which CI runs nightly.
- Columns with fewer than 8 rows per key at the cap's scale, and tables over
  1,000,000 rows.
