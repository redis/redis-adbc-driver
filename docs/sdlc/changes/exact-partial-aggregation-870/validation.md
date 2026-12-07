# Validation

See [intent](intent.md), [spec](spec.md) and [plan](plan.md).

Status: in progress. No end-to-end speedup claim yet.

The focused exact-decimal integration test passed on a dedicated three-shard
Redis Software 8.8 fixture created through `make -C go redis-up`, with effective
active 4x QPF verified by setup. Unit checks compare typed partial states with
the encoded implementation over randomized groups, NULLs, mixed decimal scales,
forced group/byte flushes, MIN/MAX, integer sums, ownership, overflow,
cancellation and visitor errors. A decoded-row microbenchmark showed 2,726 to
304 allocated bytes/row before later changes; this is local CPU-path evidence,
not an EC2 query speedup. Final tests and native EC2 runs remain pending.
