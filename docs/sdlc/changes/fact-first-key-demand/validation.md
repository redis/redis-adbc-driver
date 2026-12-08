# Validation

2026-12-08, on `main` `3ecc438e` (#900 and #901 merged); see
[intent](intent.md) and [spec](spec.md).

## Environment

- **Host:** a dedicated EC2 m6id.4xlarge (amd64, 16 vCPUs, 61 GiB, Ubuntu 24.04.5, kernel 7.0.0-1021-aws, Docker 29.1.3) in us-west-2, with its container stores on the NVMe.
- **Server:** the default fixture (`make -C go redis-up`): `redislabs/redis:latest` `sha256:679d117a…` (built 2026-11-18), Redis Software 8.2.6-58, Redis 8.8.0, RAM (no Flex), 3 shards, `noeviction`, persistence disabled, TLS, 4x QPF active and verified, 6 Search workers, `sched_policy` `mnp`, 32 proxy connections. The database was raised to 8 GiB through the management API before loading.
- **Client:** Python 3.12.3, pyarrow 26.0.1 and adbc-driver-manager 1.13.0, on the same host. It ran in the server container's Linux network namespace (TLS to `localhost:12000`, no published port), pinned to CPUs 12–15.
- **Builds** (`make build`): `base` is `main` `3ecc438e`; `change` is this branch (`374aa4b2`, both commits); `factfirst` is the fact-first commit alone (`19d58cf0`); `planfix` is `main` with only the `IN`-list planning commit.
- **Data:** `orders(id BIGINT, cust BIGINT, status INTEGER, amount BIGINT NOINDEX, note VARCHAR NOINDEX)` with 1,000,000 rows (`cust = (id-1) % 250000 + 1`, 4 orders per customer, `status = id % 16`), and `customers(cid BIGINT, region INTEGER, name VARCHAR NOINDEX)` with 250,000 rows (`region = cid % 100`). Both are managed tables loaded once by `base` through Arrow append (38.0 s and 8.7 s), with TAG key mirrors on their indexed integer columns (#900).

Only transactional (OLTP) cases ran on RAM: point joins selected by key sets, with larger-fact controls. Every result was fully fetched and checked against the data's definition.

## Point joins

One warm-up, then five timed runs per case (three for `status`), in the order
`base`, change, change, `base`. Each trial uses its own random keys, the same
in every build. The joins are `orders o JOIN customers c ON o.cust = c.cid`.

| case | fact rows | `base` medians | change medians | change vs `base` |
|---|---:|---:|---:|---:|
| `o.id IN` 10 keys | 10 | 711.24, 729.52 ms | 5.49, 5.57 ms | −99.2% |
| `o.id IN` 100 keys | 100 | 778.25, 745.78 ms | 9.62, 9.45 ms | −98.7% |
| `LEFT JOIN`, `o.id IN` 100 keys | 100 | 742.31, 714.49 ms | 8.59, 8.44 ms | −98.8% |
| `GROUP BY c.region`, `o.id IN` 100 keys | 100 | 2,363.20, 2,357.57 ms | 9.14, 8.91 ms | −99.6% |
| `o.id IN` 1,000 keys | 1,000 | 14,645.17, 13,683.29 ms | 84.67, 83.50 ms | −99.4% |
| `o.cust IN` 1,000 keys | 4,000 | 15,049.31, 14,557.15 ms | 132.32, 132.85 ms | −99.1% |
| `orders` alone, `id IN` 100 keys (control) | 100 | 5.63, 5.53 ms | 5.41, 5.34 ms | −3.7% |
| `o.id BETWEEN`, 5,000 rows (no key set) | 5,000 | 815.89, 812.77 ms | 815.95, 802.59 ms | −0.6% |
| `o.status = s`, 62,500 rows (over the limit) | 62,500 | 1,688.94, 1,734.84 ms | 1,743.99, 1,682.36 ms | +0.1% |

The last two cases are counted inside a derived table
(`SELECT count(*), sum(x.id) FROM (… join …) x`).

The first timed run's execution diagnostics:

- **`base`:** every join case read all 250,000 customers
  (`streaming_snowflake_join`, `dimension_rows` 250,000, with the parallel
  dimension reader) or, grouped, `streaming_star_join`. For 100 keys it
  processed 250,100 rows and sent 252,095 Redis commands, 250,107 of them
  HMGET.
- **Change:** each key-set case reported `fact_first_rows` (10, 100, 1,000,
  4,000) and `fact_keyed_dimensions` 1. It read only the matching customers:
  10, 100, 998 and 1,000 rows. For 100 keys it processed 200 rows and sent 125
  commands, 103 of them HMGET. Grouped, it sent 25. For 1,000 keys it sent
  1,025 commands, and 4,027 for 4,000 fact rows.
- **Controls:** the range and the over-limit `status` filter kept the streamed
  plan, the full customer read and the same rows processed. The range sent
  the same 256,995 commands. The `status` case sent one more (252,002 against
  252,001): the `FT.SEARCH … LIMIT 0 0` count that found 62,500 candidates,
  over `factFirstRows`. The lone `orders` lookup sent 127 commands in both.

## Attribution

One run of each commit alone, after the ABBA rounds, same cases and keys:

| case | `base` (mean of medians) | fact-first only | planning fix only | change |
|---|---:|---:|---:|---:|
| `o.id IN` 10 keys | 720.4 ms | 5.81 ms | 731.30 ms | 5.53 ms |
| `o.id IN` 100 keys | 762.0 ms | 14.77 ms | 728.54 ms | 9.54 ms |
| `GROUP BY`, 100 keys | 2,360.4 ms | 14.65 ms | 2,401.24 ms | 9.03 ms |
| `o.id IN` 1,000 keys | 14,164.2 ms | 12,572.43 ms | 809.36 ms | 84.09 ms |
| `o.cust IN` 1,000 keys | 14,803.2 ms | 14,170.97 ms | 814.50 ms | 132.59 ms |

The 1,000-value `IN` list's planning (`impliedJoinConjuncts`) accounted for
about 9–16 s of each 1,000-key query in `base` and in the fact-first build.
That is their time less that of the build with the planning fix, and it
varied between runs (10,428 to 16,227 ms in `base`'s first round). With only
the planning fix, the 1,000-key joins took about as long as the 100-key join,
0.8 s, still reading every customer. At 100 keys the planning cost about 5 ms
(14.8 ms against 9.5 ms). The fact-first read alone cut the dimension read
(`dimension_rows` 10 to 1,000) but not the planning. Both are needed for the
1,000-key cases.

## Suites

- **Unit:** `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...` passed;
  `gofmt -l` printed nothing and `go vet` found nothing. After the rebase
  onto `3ecc438e`, `go vet .` and the join, star, snowflake and fact-key unit
  tests passed again.
- **Focused tests before the fix:** `TestSQLStreamedJoinSmallKeyedFactReadsFirst`
  failed before the change (no `fact_first_rows`, and every customer
  processed). `TestImpliedJoinConjunctsInListIsItself` failed before the
  planning fix (2,000 conjuncts, 35.8 s).
- **Full Software suite,** on the same EC2 host after the measurement. It used
  CI's layout: 4 snapshot shards, then 3 ordinary shards. Each shard had a
  fresh default fixture (3 shards, 4x QPF, proxy endpoint) with its own
  Compose project, ports and `TMPDIR`. It ran
  `scripts/ci_go_suites.py run` on this branch (`374aa4b2`), 19:50–20:12 UTC.
  Every shard exited 0, and `ci_go_suites.py verify` passed:
  - ordinary: 2,298 unique tests completed, 467 skipped (reported explicitly);
  - snapshot: 1,002 unique tests completed, 109 skipped (reported explicitly).

  `TestSQLStreamedJoinSmallKeyedFactReadsFirst` passed all eight of its
  cases there, and `TestSQLSnowflakeJoinsManaged` passed, including its
  spilled case.

Not run: the OSS Cluster API shards, Flex (the change is RAM only, and Flex
keeps its plans) and `make validate`.

The host ran for about 45 minutes and was terminated, with its security group
deleted, after the results were copied.

## After merging `main` `4b924c4d`

#902 (column-typed streamed join dimension rows, #679) and #903 merged after
the measurement. They changed `join_stream.go`, `join_snowflake.go` and
`star_fact_demand.go`, and the branch merged them without conflicts. The
fact-first read copies the fact rows it keeps, as #902's reused scan row maps
require (`scanItemWhere`). On the merged tree:

- `go vet ./...` and the unit-only pass passed.
- On a local Software fixture (macOS, published port; correctness only),
  `TestSQLStreamedJoinSmallKeyedFactReadsFirst` (all eight cases) and
  `TestSQLSnowflakeJoinsManaged` passed, as did the other streamed and
  snowflake join tests.

The timings above are on `3ecc438e`, before #902. They were not re-measured.
