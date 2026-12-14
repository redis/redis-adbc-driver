# Intent

Requested 2026-12-07; implemented and validated 2026-12-08 UTC.
Status: complete, awaiting human maintainer review. Requestor: Albert Wong, in this development chat.

Reduce intermediate Go allocations when managed queries consume Search aggregate
cursor replies. Decode owned raw RESP directly into the driver's row format,
extending the existing unmanaged key-only transport without changing SQL values,
snapshot visibility or cursor ownership. See [spec](spec.md), [plan](plan.md) and [validation](validation.md).
Implementation: [PR #882](https://github.com/redis/redis-adbc-driver/pull/882).

Rerun SSB (13 queries), TPC-H (22) and TPC-DS (99), all at SF 0.1, against Redis,
DuckDB, PostgreSQL and ClickHouse on AWS EC2. Redis must use Software RAM with
active, independently verified 4x QPF. Preserve reusable scripts and independently
validated complete-fetch results in GitHub. Larger scales are excluded.
