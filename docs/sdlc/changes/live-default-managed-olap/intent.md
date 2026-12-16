# Intent: live by default, managed for OLAP

PR: [#1174](https://github.com/redis/redis-adbc-driver/pull/1174) (draft).

Date: 2026-12-16. Source: `72c3c7f7`. Requestor: Albert Wong.
Status: implementation for draft PR; no release or human review recorded.

The user requested a new rule: the Redis driver defaults to live mode, while
OLAP workloads and benchmarks explicitly use managed mode. Previously ordinary
ADBC connections defaulted to managed tables. New connections should expose
application-owned HASHes and driver-owned indexes without an opt-in.

Preserve existing table/schema ownership, managed-only API contracts, historical
benchmark provenance, and deliberately labeled live/unmanaged comparisons. No
benchmark reruns, performance claims, or migration of existing data are included.

See [specification](spec.md) and [plan and verification](plan.md).
