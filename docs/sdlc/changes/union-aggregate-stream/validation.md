# Validation

2026-11-30 (UTC). Base: main `bd31b25a`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.**
- **TPC-DS SF1 Q14 on Software Flex** now completes: 86.6 s, 100 rows, with in-use heap under 72 MB throughout. Without the change, client memory rose to 6.8 GiB, and the client was OOM-killed at its 8 GiB limit in a run that got further.
- **Time:** it still reads 9.8M rows from flash, so it is over the 60 s deadline.
- **All 99 TPC-DS queries** validate at SF 0.1, with rows read unchanged. Q14 is 1.4× faster there, and the other set-operation queries checked are unchanged.

## Unit and integration tests

- **`TestStreamedUnionAggregate`** (no Redis), over in-memory tables. Each case is compared with the materialized result, toggling the path:
  - Streamed:
    - Q14's three-branch average of joins;
    - a consumer WHERE with `COUNT`, `SUM` and `MAX`;
    - grouping with `HAVING`;
    - branch types converted (integer, decimal, a literal);
    - `ORDER BY` and `LIMIT` in the consumer;
    - a branch that fails (division by zero), with the same error.
  - Not streamed:
    - plain branches, which keep the deferred UNION;
    - `UNION` without `ALL`;
    - a window in the consumer;
    - a limited branch;
    - an aggregate branch;
    - a non-aggregate consumer.
- **`TestSetOperationBranchesStreamDistinct`**:
  - Streamed: `INTERSECT`, a three-way `INTERSECT`, `EXCEPT`, `UNION`, and converted types, each over join branches.
  - Not streamed: `INTERSECT ALL` and `EXCEPT ALL`.
- **Failures recorded first:**
  - With the stream-only view disabled, the six streamed cases of `TestStreamedUnionAggregate` failed.
  - With the branch path off, the five distinct cases of `TestSetOperationBranchesStreamDistinct` failed.
  - The results were equal either way.
- **Unit-only suite:** `cd go && env -u REDIS_URI -u REDIS_FLEX_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...` passes.
- **Integration:** the union, set operation, distinct, CTE, view, deferred, aggregate, subquery and Flex tests pass, through `software-setup.sh --exec` on a Software RAM fixture with verified 4x QPF.

## Deployment

The TPC-DS fixture of [#729](https://github.com/redis/redis-adbc-driver/pull/729) through [#744](https://github.com/redis/redis-adbc-driver/pull/744):
- Redis 8.8.0 Flex, 1 shard, 8 GiB RAM tier of 64 GiB, verified 4x QPF, TLS.
- TPC-DS SF1 in `tpcds` and SF 0.1 in `tpcds01`, managed tables.
- A 4-CPU / 8 GiB Linux client in the server's network namespace.

Libraries:
- with this change: `471e47ca…`;
- without it (main's driver code, the build of #744): `e6570dc3…`.

The SF1 runs used builds of the same trees that record each stage and write a Go heap profile every 10 s.

## TPC-DS SF 0.1 on Flex

`run.py tpcds --reuse-loaded`: **99 of 99 validated**. Rows read are the same in every query as in the previous run.

**Same-fixture A/B,** harness focused runs alternating the libraries, for Q14 and the set-operation queries:

| Query | without | with | without | with |
|---|---:|---:|---:|---:|
| Q14 | 6.33 s | **4.35 s** | 5.82 s | **4.38 s** |
| Q38 (`INTERSECT`) | 0.95 s | 1.01 s | 0.95 s | 0.91 s |
| Q87 (`EXCEPT`) | 1.02 s | 1.03 s | 0.97 s | 0.89 s |
| Q8 (`INTERSECT`) | 0.10 s | 0.09 s | 0.10 s | 0.11 s |

Q38's and Q87's branches are `SELECT DISTINCT`, so they keep their existing path. The suite's 1.71 s for Q87 was noise.

## TPC-DS SF1 Q14 on Flex

**Without the change** (main `66d37419`):
- **240 s heap profile:** it timed out with 1.66 GB in use. 30% was `avg_sales`' materialized union rows (`evalItems` under `runSetOp`), 45% decoded rows in streamed join chunks, and 16% `starRowProbe.ownedRow`.
- **175 s run:** client memory rose steadily to 6.9 GiB.
- **A/B run:** the client was OOM-killed at 8 GiB.

**With only the stream-only view** (`29d1030c`): it completed in 153.5 s, 100 rows. But client memory peaked at 6.8 GiB around 125 s, with 3.5 GB of heap in `cross_items`' `INTERSECT` branches (`snowflakeJoinRows`, `selectScanned`, `runSetOp`).

**With both parts:** **completed in 86.61 s, 100 rows**, 9,797,586 rows read. In-use heap, sampled every 10 s, stayed between 27 MB and 72 MB, and client memory under about 1 GB.

## Not covered

- **The 60 s deadline:** Q14 at SF1 still exceeds it on this fixture, reading three years of each channel twice.
- **Other readers of a derived `UNION ALL`** still materialize it.
- **The PostgreSQL differential corpus** was not run locally; see the PR's CI.
- **Review:** human review is pending.
