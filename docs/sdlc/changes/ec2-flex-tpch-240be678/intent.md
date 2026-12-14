# Intent

Requested 2026-12-04 in a development session: "create as many ec2 instances needed to work on github issues related to tpc-h in parallel". After that fleet's TPC-H fixes had merged, the session ran one full TPC-H SF1 pass on main `240be678` to measure them together. The user approved posting the result on [#648](https://github.com/redis/redis-adbc-driver/issues/648#issuecomment-7430808248) ("Yes, post it") and then asked for a PR that keeps the records. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Context on main before this run:
- **SF1 on EC2 at main `681dcd68`** validated 14 / 22 TPC-H queries ([ec2-flex-suites](../ec2-flex-suites/validation.md#sf1)). Its `lineitem` index needed a 20,000-row rewrite before the compaction gate passed.
- **Driver changes merged since then**, all included in `240be678`:
  - [#818](https://github.com/redis/redis-adbc-driver/pull/818) (Q21), [#819](https://github.com/redis/redis-adbc-driver/pull/819) (Q1), [#822](https://github.com/redis/redis-adbc-driver/pull/822) (Q4), [#825](https://github.com/redis/redis-adbc-driver/pull/825) (Q9), [#833](https://github.com/redis/redis-adbc-driver/pull/833) (join reader window proof) and [#834](https://github.com/redis/redis-adbc-driver/pull/834) (TAG key mirrors, Q3 and Q10).
  - [#821](https://github.com/redis/redis-adbc-driver/pull/821): the indexed-row-ID proof of a large new Flex index runs after its next disk GC cycle ([#809](https://github.com/redis/redis-adbc-driver/issues/809)), so a fresh load should pass the gate without a rewrite.
- **Merged after `240be678`, so not measured here:** [#835](https://github.com/redis/redis-adbc-driver/pull/835) (Q5 union batches), [#846](https://github.com/redis/redis-adbc-driver/pull/846) (Q2: no join-reader window counts in correlated runs) and [#847](https://github.com/redis/redis-adbc-driver/pull/847) (TAG key union batches).

Outcome wanted: one pass of every TPC-H query on that main, on Redis Software Flex v2 with Search on disk, on a newly loaded database whose indexes pass the compaction gate without any rewrite. Rerun the queries that time out to see whether the result repeats.

Scope:
- Measurement only. No driver or harness change.
- TPC-H only; direct Redis ADBC only.
- Not claimed: speedups, or a controlled comparison with the `681dcd68` pass (another fixture history, host and build).
