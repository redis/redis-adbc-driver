# Intent

2026-12-09 (UTC). Requested in a Claude Code session, as a measurement task
started from the session that answered why the driver reads Flex rows one at a
time. On `main` `ba2ece47` (after PR
[#915](https://github.com/redis/redis-adbc-driver/pull/915)). See
[spec](spec.md), [plan](plan.md) and [validation](validation.md).

## Problem

A ClickBench 10M-row pilot on Redis Software 8.2.6-58 Flex v2 (Search 8.8.8,
one shard, 64 GiB with 8 GiB RAM) timed out on 35 of 43 queries. Their full
scans read about 4,000 rows/s with one reader and 7,000 rows/s with 32
workers, with the shard near 600% CPU. In Flex mode, managed scans walk exact
row-ID directories and pipeline one `HMGET` per row (`fetchHashCommands`,
1,000 commands per round trip). Redis has no multi-key HASH read, so each row
is its own key lookup and, when the value is not cached, its own flash read.

The driver has one server-side batch: `hashBatchRead`, a read-only Redis
Function that reads up to 128 row HASHes per `FCALL_RO`
([#871](https://github.com/redis/redis-adbc-driver/issues/871),
[hash-batch-reads](../../../hash-batch-reads.md)). It is opt-in everywhere
(`adbc.redis.hash_batch_reads`, default false, because it regressed broad
reads on Software RAM), and `hashBatchEligible` refuses it in Flex mode even
when the option is on. No Flex measurement of it existed.

## Desired outcome

Evidence for one decision: keep batch reads refused in Flex mode, or allow
them there. Specifically, on Software Flex v2 with Search on disk:

- scan throughput, shard CPU and Flex RAM/flash counters with and without
  batch reads, for a table that fits the RAM tier and one that exceeds it,
  over several runs in steady host memory;
- whether a Redis Function reading keys whose values are on flash blocks the
  shard or is refused;
- whether the Flex 24 MiB function argument ceiling and the Lua heap limit
  matter for batches of up to 128 rows of ClickBench's 105 columns.

## Decisions

- Measurement first, with no behavior change. A test-only gate admits Flex
  mode; production never sets it.
- Enable only if batching is clearly faster and safe; otherwise record the
  evidence and keep the refusal.
- A dedicated `flex-setup.sh` fixture with verified 4x QPF; managed tables;
  never Community, RESP2 or Valkey.
- No push or pull request without the user's approval.

## Exclusions

- Index pushdown, candidate planning (#915 already covers selective ungrouped
  aggregates) and the RAM default of `adbc.redis.hash_batch_reads`.
- Upstream Flex defects, which go to Jira rather than this repository.
