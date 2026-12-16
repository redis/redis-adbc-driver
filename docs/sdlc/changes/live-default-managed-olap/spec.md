# Contract

PR: [#1174](https://github.com/redis/redis-adbc-driver/pull/1174) (draft).

Date: 2026-12-16. Source: `72c3c7f7`. Status: implemented, draft review pending.
See [intent](intent.md) and [plan](plan.md).

- Ordinary ADBC database creation defaults to live visibility, live schema
  ownership and `redis_live` for unqualified names. New named schemas are live.
- Explicit `schema_ownership=managed` defaults the namespace to `public`.
  `live_tables=false` defaults ownership and namespace to managed/public.
  Explicit caller options win, independent of map iteration order.
- Retained-result-only connections retain managed defaults. Explicitly enabling
  incompatible live visibility remains refused. Managed-only native readers
  and HASH-copy APIs retain explicit managed defaults without mutating inputs.
- Existing schemas/tables retain their ownership. In particular, existing
  `public` tables remain managed; there is no implicit data conversion.
- OLAP/ClickBench runners, analytical examples and existing managed test fixtures
  explicitly select managed mode. Keep live/unmanaged comparisons and archived
  results labeled with actual settings.
- Live writes retain per-row/partial-write semantics. DROP unregisters while
  retaining HASH data. Arrow creation still requires explicit live_source;
  Arrow append can target a SQL-precreated table. Replacement consent is unchanged.
- Python doctor checks live mode by default and explicitly configures managed
  mode when requested. Sling's historically validated managed recipe selects
  managed mode explicitly; no live Sling run is claimed.

This is a breaking source-build default change, not a claim about older releases.
No ACL, storage protocol, live prefix, snapshot, or data-deletion checks are relaxed.
