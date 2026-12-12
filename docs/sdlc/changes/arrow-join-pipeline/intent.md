# Pipeline Arrow table-join probe requests

Drafted on 2026-12-12 for Albert Wong from driver main at `d6730974`, and tested against Arrow module
baseline `24a8461`. The PR branch was rebased onto driver `be74d230`.

The driver currently waits after every group of up to four probe pages even
though non-final groups read the same immutable build. The existing
[SF 0.1 results](../../../../benchmarks/olap-release/results/postgresql-inspired-sf01-ec2-2026-12-12/README.md)
record 18 parallel probe reductions for several Star Schema Benchmark queries.
PostgreSQL's libpq pipeline mode removes analogous waits between database
commands that can be sent together.
[PostgreSQL pipeline documentation](https://www.postgresql.org/docs/18/libpq-pipeline-mode.html)

Use the ordered Arrow RESP pipeline for independent probe commands. Keep
Redis Software routing, statement snapshots and SQL aggregation semantics.

See the [specification](spec.md) and [verification plan](plan.md).
