# Reuse ordered inputs during window execution

Drafted 2026-12-12 for Albert Wong from driver main at `10fd7b84`.

The window executor groups rows into partitions and sorts every partition
before computing peer groups. Ordered projections and generated streams can
arrive in some or all of the required order. PostgreSQL's incremental sort
uses a known prefix of the requested ordering to reduce sorting work.
[PostgreSQL 19 release notes](https://www.postgresql.org/docs/19/release-19.html)

Use the actual input rows to verify their order and retain stable ties.

See [specification](spec.md) and [verification](plan.md).
