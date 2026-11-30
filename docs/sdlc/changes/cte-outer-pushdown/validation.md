# Validation

2026-11-29 (UTC). Base: main `88a59736`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.**
- **TPC-DS SF1 Q78 on Software Flex** now completes: 141.3 s, 100 rows. Without the change its client was OOM-killed at the 8 GiB limit. It is still over the 60 s statement deadline.
- **At SF 0.1** all 99 TPC-DS queries validate. Q78 reads 149,844 rows instead of 773,081, and is 4× faster in a same-fixture A/B.

## Unit tests (no Redis)

- **`TestCTEPushdownLeftJoin`,** nine cases over two grouped WITH queries. Each checks every FROM item's relation and equal rows with and without the pushdown:
  - Q78's shape: unqualified, two ON equalities, a preserved-side filter: 3 and 3 rows of 8.
  - Qualified references.
  - Two NULL-supplying references to one WITH query, sharing `bm = 1 OR bk = 2`.
  - No constant: only the preserved side is pushed.
  - A WHERE on the NULL-supplying side: only the implied equality is pushed.
  - A non-equality ON, RIGHT JOIN and an unknown FROM item: nothing is pushed into them.
  - One WITH query on both sides.
- **Failures recorded first:** before the change, the plan cases failed with every relation at 8 rows. The existing `TestCTEPushdownPlan` cases are unchanged.
- **Unit-only suite:** `cd go && env -u REDIS_URI -u REDIS_FLEX_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...` passes.
  - Its first run found that resolving unqualified columns without a LEFT JOIN materialized a single reference over a `UNION ALL`, instead of keeping it a deferred view (`TestDeferredUnionStructureAndResults`).
  - Unqualified columns are now resolved only in FROM lists with a LEFT JOIN.

## Integration tests

The CTE, subquery and join integration tests (`-run 'CTE|Cte|With|Recursive|Subquer|Outer|Left|Join'`) pass, run through `software-setup.sh --exec` on a Software RAM fixture with verified 4x QPF.

## Deployment

The TPC-DS fixture of [#729](https://github.com/redis/redis-adbc-driver/pull/729) through [#737](https://github.com/redis/redis-adbc-driver/pull/737):
- Redis 8.8.0 Flex, 1 shard, 8 GiB RAM tier of 64 GiB, verified active 4x QPF, TLS, AOF every second.
- TPC-DS SF1 in `tpcds` and SF 0.1 in `tpcds01`, managed tables.
- A 4-CPU / 8 GiB Linux client in the server's network namespace.

Libraries, of main's driver code (`4ff23edc`), without and with this change: `63741c82…` and `48eb2c4f…`. The SF1 profile used an earlier build of the change, which also resolved unqualified columns without a LEFT JOIN; Q78 has LEFT JOINs, so its plan is the same.

## TPC-DS SF 0.1 on Flex

`run.py tpcds --reuse-loaded` with this change: **99 of 99 validated**.
- **Plans:** only Q78 changed: 773,081 rows read, now 149,844.
- **Times:** Q14 was slower with identical rows read; noise on this fixture, as before.

**Same-fixture A/B,** harness focused runs alternating the libraries:

| Query | without | with | without | with |
|---|---:|---:|---:|---:|
| Q78 | 5.35 s | **1.31 s** | 5.09 s | **1.28 s** |

## TPC-DS SF1 Q78 on Flex

Profiles: single runs in fresh clients with a 180 s deadline and a local build that records each stage.
- **Without the change,** the client was OOM-killed: `Killed`, at its 8 GiB limit. Earlier, with the harness's 60 s deadline, it timed out in a serial aggregate after reading 3.16M rows.
- **With the change:** 141.3 s, 100 rows, 3,814,563 rows read, 3.0 GB of heap.
  - `ws` and `cs` read only their year-2000 candidates: 142k and 287k rows, 3 s and 2 s.
  - `ss` read all 2,880,404 rows of `store_sales` (90 s). Its year-2000 candidates, about 576k, exceed the shared candidate budget of 524,288, so it reads the whole directory.

## Not covered

- **The 60 s deadline:** Q78 at SF1 still exceeds it on this fixture. `ss`'s candidates are just over the shared budget, and the cold read rate is low.
- **The PostgreSQL differential corpus** was not run locally; see the PR's CI.
- **Review:** human review is pending.
