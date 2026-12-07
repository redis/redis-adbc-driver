# Optimized driver: SF 0.1 EC2 comparison

Driver source: `4a0b6be5a26df2d6371bf9ce88aeb82aa1df62bc` (#870).
All 134 queries passed on four engines: 2,144 fully fetched, validated outputs.
Redis Software RAM used verified active 4x QPF. No SF 1/SF 10 tests.

See the [complete paired methodology](../README.md), [per-query results](RESULTS.md),
[summary](summary.json), and [every before/after query](../COMPARISON.md).
Source/query SHA manifests, worker/library identity, resource observations and
independent pre/postflight proofs are retained under each suite directory.
The same data was reused without reloading after the frozen baseline pass.
