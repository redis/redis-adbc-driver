# Validation

2026-12-08, on `main` `e2080bcf` (#905 and #906 merged); see
[intent](intent.md) and [spec](spec.md).

## Environment

- **Host:** a dedicated EC2 m6id.4xlarge (amd64, 16 vCPUs, 61 GiB, Ubuntu 24.04.5, kernel 7.0.0-1021-aws, Docker 29.1.3) in us-west-2, with its container stores on the NVMe.
- **Server:** the default fixture (`make -C go redis-up`): `redislabs/redis:latest` `sha256:679d117a…` (built 2026-11-18), Redis Software 8.2.6-58, Redis 8.8.0, RAM (no Flex), 3 shards, `noeviction`, persistence disabled, TLS, 4x QPF active and verified, 6 Search workers, `sched_policy` `mnp`, 32 proxy connections. The database was raised to 8 GiB through the management API before loading.
- **Client:** Python 3.12.3, pyarrow 26.0.1 and adbc-driver-manager 1.13.0, on the same host. It ran in the server container's Linux network namespace (TLS to `localhost:12000`, no published port), pinned to CPUs 12–15.
- **Builds** (`make build`): `base` is `main` `e2080bcf`, and `change` is this branch's code commit `6b3c5aaf`. The later commits change only documents.
- **Data:** as in [#905's validation](../fact-first-key-demand/validation.md). `orders` has 1,000,000 rows (`cust = (id-1) % 250000 + 1`, 4 orders per customer, `status = id % 16`) and `customers` 250,000. Both are managed tables loaded once by `base` through Arrow append, with TAG key mirrors on their indexed integer columns. #906's `keyUnionLimit` is 16,384 keys for both.

Only transactional (OLTP) cases ran on RAM. Every result was fully fetched and checked against the data's definition.

## Joins

One warm-up, then five timed runs per case (three for `status`), in the order
`base`, change, change, `base`. Each trial uses its own random keys, the same
in every build. The joins are `orders o JOIN customers c ON o.cust = c.cid`,
counted in a derived table (`SELECT count(*), sum(x.id) FROM (… join …) x`),
except the grouped case.

| case | fact rows | `base` medians | change medians | change vs `base` |
|---|---:|---:|---:|---:|
| `o.id IN` 1,000 keys (control: #905's limit) | 1,000 | 43.25, 42.19 ms | 44.90, 44.95 ms | +5.2% |
| `o.id IN` 2,000 keys | 2,000 | 631.17, 659.95 ms | 99.30, 100.66 ms | −84.5% |
| `o.id IN` 5,000 keys | 5,000 | 736.00, 738.60 ms | 254.17, 250.08 ms | −65.8% |
| `LEFT JOIN`, 5,000 keys | 5,000 | 730.06, 725.68 ms | 254.47, 259.26 ms | −64.7% |
| `GROUP BY c.region`, 5,000 keys | 5,000 | 2,448.90, 2,421.76 ms | 291.63, 293.84 ms | −88.0% |
| `o.id IN` 10,000 keys | 10,000 | 920.16, 907.03 ms | 550.38, 548.06 ms | −39.9% |
| `o.id IN` 16,000 keys | 16,000 | 1,170.61, 1,188.09 ms | 980.87, 974.01 ms | −17.1% |
| `o.cust IN` 2,000 customers | 8,000 | 730.82, 721.79 ms | 191.15, 196.77 ms | −73.3% |
| `o.cust IN` 4,000 customers | 16,000 | 911.70, 878.93 ms | 395.88, 412.64 ms | −54.8% |
| `o.cust IN` 10,000 customers | 40,000 | 1,454.36, 1,425.67 ms | 1,089.06, 1,099.55 ms | −24.0% |
| `o.cust IN` 16,000 customers | 64,000 | 2,091.49, 2,013.76 ms | 1,922.28, 1,921.05 ms | −6.4% |
| `o.status = s` (15,625 customers) | 62,500 | 1,528.74, 1,536.73 ms | 1,307.94, 1,307.50 ms | −14.7% |
| `o.status IN (s, t)`, over the limit | 125,000 | 3,296.00, 3,281.51 ms | 3,404.81, 3,364.94 ms | +2.9% |
| `o.id BETWEEN`, 5,000 rows (no key set) | 5,000 | 648.05, 627.13 ms | 662.12, 648.57 ms | +2.8% |
| `orders` alone, `id IN` 5,000 keys (no join) | 5,000 | 94.92, 94.08 ms | 98.11, 103.53 ms | +6.7% |

The last row runs no join code, so it is the same code in both builds. Its
6.7% is the variation between builds. The 1,000-key join (+5.2%) and the two
controls (+2.8% and +2.9%) sent the same Redis commands and used the same
plans in both builds.

The first timed run's execution diagnostics:

- **`base`:** every join over 1,000 keys was a `streaming_snowflake_join`
  that read all 250,000 customers with the parallel dimension reader. For
  2,000 keys it processed 252,000 rows and sent 253,997 Redis commands. The
  fact's own long `IN` list was a mirror union (#906).
- **Change:** each key-set case reported `fact_first_rows` (2,000 to 64,000)
  and `fact_keyed_dimensions` 1. It read only the customers of the fact's
  keys (1,997 to 16,000, and 15,625 for `status`) by one mirror union,
  serially (`parallel_dimensions` 0). For 2,000 keys it processed 3,997 rows
  and sent 2,039 commands. For 16,000 customers' 64,000 orders it sent 64,046
  against `base`'s 316,003. For `status` it sent 44, since Search replies
  returned the rows, against 252,002.
- **Controls:** the 1,000-key join used #905's plan in both builds (1,025
  commands). The 125,000-row `status IN` list is over the fact limit, and
  both builds ran the same `parallel_streaming_star_join` (1,259,811
  commands). The range has no key set: both builds read every customer in
  parallel.

The gain shrinks as the keys approach 16,384. The fact's rows and the
dimension's long union then cost nearly as much as reading every customer,
but no measured case at or under the limit was slower.

## Suites

- **Unit:** `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...` passed,
  `gofmt -l` printed nothing and `go vet ./...` found nothing.
- **Focused test before the change:** `TestSQLStreamedJoinLongFactKeys` failed
  with `main`'s `join_fact_first.go` (and its unit tests) on a local Software
  fixture (macOS, published port; correctness only). All four of its cases
  planned no fact-first read and read all 12,001 customers. With the change
  it passed, together with `TestSQLStreamedJoinSmallKeyedFactReadsFirst`.
- **Full Software suite,** on the EC2 host after the measurement. It used
  CI's layout: 4 snapshot shards, then 3 ordinary shards. Each shard had a
  fresh default fixture (3 shards, 4x QPF, proxy endpoint) with its own
  Compose project, ports and `TMPDIR`. It ran `scripts/ci_go_suites.py run`
  on `6b3c5aaf`, 22:54–23:16 UTC. Every shard exited 0, and
  `ci_go_suites.py verify` passed:
  - ordinary: 2,322 unique tests completed, 467 skipped (reported explicitly);
  - snapshot: 1,004 unique tests completed, 109 skipped (reported explicitly).

  Both fact-first integration tests passed there.

Not run: the OSS Cluster API shards, Flex (the change is RAM only) and
`make validate`.

The host ran for about 35 minutes and was terminated, with its security group
deleted, after the results were copied.

## After merging `main` `786ad064`

#908 (transient join rows, #679) merged after the measurement and changed
`join_stream.go`. It already reports `transient_rows` in the fact-first
plans. The branch merged it without conflicts. On the merged tree:

- `go vet ./...` and the unit-only pass passed.
- On the local Software fixture (correctness only),
  `TestSQLStreamedJoinLongFactKeys`,
  `TestSQLStreamedJoinSmallKeyedFactReadsFirst` and
  `TestSQLSnowflakeJoinsManaged` passed.

The timings above are on `e2080bcf`, before #908. They were not re-measured.
