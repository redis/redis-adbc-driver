# Direct COPY, Redis and Arrow benchmark intent

Date: 2026-12-17 UTC. Requestor: repository user. Status: measured and independently validated.
Driver source: b1750038f245311d31b4eeb61f6e41f556a3ae19.

Measure load and full read throughput for 1,000 and 10,000 identical 105-column
records on task-exclusive hosts. Bypass the Redis Software network proxy and use
the merged dynamic-limit driver/module. Preserve separately labeled native,
live, unmanaged and managed comparisons, with and without secondary indexes.
Do not change production driver or module limits in this experiment.

See [spec](spec.md), [plan](plan.md) and
[benchmark documentation](../../../../benchmarks/direct-copy-arrow/README.md).
