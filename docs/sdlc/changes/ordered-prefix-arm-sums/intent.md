# Evaluate inner prefix sums on demand

2026-12-13. Draft follow-up to [#1000](https://github.com/redis/redis-adbc-driver/pull/1000) and [#1002](https://github.com/redis/redis-adbc-driver/pull/1002).

A small ordered limit can stop after visiting a few item partitions. Keep each arm's complete exact grouped reductions and advance its prefix window only for partitions whose values the outer window reads.

[Specification](spec.md) · [Verification plan](plan.md)
