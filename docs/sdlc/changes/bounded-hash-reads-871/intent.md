# Intent

Date: 2026-12-07. Status: implemented and validated; awaiting maintainer review.
User request: implement [#871](https://github.com/redis/redis-adbc-driver/issues/871),
then rerun SSB, TPC-H and TPC-DS at SF 0.1 on AWS EC2 with Redis Software RAM
and independently verified active 4x QPF. Preserve scripts and validated evidence
in GitHub. No larger scales are authorized by this benchmark request.

Projected HASH reads currently send field names and decode a command per row.
Evaluate a bounded read-only Redis Function over immutable published rows,
keeping exact SQL values, snapshot visibility, ACL and uncertain-reply semantics.
Do not change aggregation, fixtures, SQL or server versions in this experiment.
See [spec](spec.md) and [plan](plan.md).
