# Intent

Requested 2026-12-05 (UTC) by the TPC-H Q5 workstream's development session, as a follow-up to [flex-union-batch-size](../flex-union-batch-size/intent.md) ([#835](https://github.com/redis/redis-adbc-driver/pull/835), [#636](https://github.com/redis/redis-adbc-driver/issues/636)). Base: main `44424e9d`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Since [#834](https://github.com/redis/redis-adbc-driver/pull/834) ([flex-q3-q10-tag-key-mirror](../flex-q3-q10-tag-key-mirror/spec.md)), every integer column of a new Flex index has a TAG key mirror, and a key demand on it is one TAG union, `@__adbc_ktag_<field>:{k1|k2|…}`. Its batches hold `flexTagUnionBatchTerms` (8,192) keys, the last holding the rest, and a union within Search's result limit is split only from 16,384 keys. #835 sizes NUMERIC range unions by Search worker instead (`flexUnionBatchSize`: about 8 batches per worker for 6 workers, at least as many ranges as the rest of the query's `|` count). It left TAG unions as main reads them, unmeasured on a mirrored load.

The request:
- Measure how TAG key mirror unions read TPC-H SF1's large fact demands on Redis Software Flex: Q5's, Q9's and Q2's demands, at main's batches and at a few alternatives, with the driver's per-batch pipeline.
- Then run Q5 with the harness protocol in ABBA order.
- Decide whether TAG unions should be sized like NUMERIC range unions. If a size wins without slowing other reads, implement it with tests and records; otherwise record a finding.

The request assumed that Q5's `lineitem` demand on a mirrored load is a TAG union of 2,003 ASIA supplier keys, read over the result limit as 3 batches. The measurement found another demand ([validation](validation.md#what-main-sends)).

Outcome wanted:
- TAG unions are read in batches that spread their Search work over the workers, without multiplying the cost of the rest of the query that every batch repeats.
- Reads that main already spreads over every worker, and reads that are cheap as one query, are unchanged.
- No TPC-H SF1 query is slower on the same host, and the queries whose reads change are no slower than main's under the harness protocol.
- NUMERIC range unions, the keyed semi-join's batches, budgets, proofs and fallbacks are unchanged.

Out of scope: NUMERIC range unions (#835), demand limits, which demand the planner chooses, SSB and TPC-DS loads (none with mirrors was available), and Search's own per-term cost.
