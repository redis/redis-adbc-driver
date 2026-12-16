# Mode default schemas: specification

Date: 2026-12-16. Source: `9ca274e3`. Status: implementation.
See [intent](intent.md) and [plan](plan.md).

Live ownership defaults to `redis_live`; managed ownership (including disabled
live tables and retained readers) defaults to `redis_managed`. Database
`foreign_indexes_mode=unmanaged` takes precedence and selects `redis_unmanaged`.
Explicit `default_schema` always wins, regardless of option setting order.
Connection-level mode changes retain the session's chosen schema.

HASH inspection/copy/managed adoption default to `redis_managed`; unmanaged
adoption defaults to `redis_unmanaged`. Explicit adoption destination schemas
and database schema options win. Both new non-live defaults exist as built-in
schemas alongside legacy `public`. No table moves or ownership conversions.
Foreign discovery retains `redis_foreign`, including its existing ownership
checks; its qualified names remain required. Named catalogs retain `public`.

Validate defaults, deferred options, overrides, schema visibility and real HASH
adoption on Redis Software with verified 4x QPF. Historical benchmarks keep
explicit schemas and historical labels.
