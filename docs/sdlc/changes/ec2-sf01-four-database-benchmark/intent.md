# Intent

Date: 2026-12-07. Requestor: Albert Wong. Author: Codex.
Base: `4a641e2f`. Status: implemented and measured; maintainer review pending.

Run SSB, TPC-H and TPC-DS at SF 0.1 on dedicated EC2 instances against native
DuckDB, Redis ADBC on Redis Software with verified active 4x QPF, PostgreSQL
ADBC, and ClickHouse returning Arrow. Validate all complete results and retain
public methodology, query timings, SQL and validation evidence on GitHub.
SF 1 and SF 10 are explicitly excluded. Infrastructure, data, credentials,
internal policy references and license material remain private.

See [spec](spec.md) and [plan](plan.md).

Evidence: [validation](validation.md), [PR #869](https://github.com/redis/redis-adbc-driver/pull/869).
