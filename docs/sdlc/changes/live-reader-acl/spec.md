# Spec

2026-12-09; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Policy

- `SnapshotReaderOptions{LiveTables bool}` and
  `SnapshotReaderPermissionsFor(domain, options)` (Go). `SnapshotReaderPermissions`
  is `SnapshotReaderPermissionsFor` with no options and returns the same policy
  as before.
- With `LiveTables`, the ACL is the default ACL followed by
  `rbacLiveReaderACL`:

  ```text
   %R~adbc:{meta}:live:1:* %R~adbc:{meta}:snapshot:17:workspace:*:live_schemas
  ```

  Format, namespace and registry are unchanged: the option changes no lease
  domain.
- `adbc:{meta}:live:1:*` covers the `redis_live` registry, named schema
  registries and state keys (`schema:<id>:tables`, `schema:<id>:state`) and the
  creation claims. They hold registrations, never row values; the driver builds
  no other key under `livePrefix`.
- `workspace:*:live_schemas` covers the published value of the live schema map
  (`liveSchemasKey` resolved to the workspace that published it). Import
  journals, which hold row values, are `workspace:<id>:import:rows:<id>` and
  `…:import:keys:<id>` with hex IDs, so they never match. User names in key
  suffixes are escaped (`:` becomes `%3A`): another key ends in `:live_schemas`
  only when a whole name is `live_schemas`, as in a table, view, sequence or
  schema of that name, families the default policy already grants, or a
  materialized-view reader lease (`matview:readers:<escaped prefix>`), which
  holds reader registrations, not row values.
- Both are read-only (`%R~`). The command profile, the FCALL selector and the
  lease selectors are unchanged.

## CLI and Python

- `redis-adbc reader-acl -domain <d> [-live-tables]` prints
  `SnapshotReaderPermissionsFor(d, {LiveTables})`.
- `scripts/snapshot_reader_acl.py`: `reader_policy(domain, live_tables=False)`
  passes `-live-tables` to that CLI, and `reader_rules(domain, prefixes=(),
  live_tables=False)` passes it through, so both generators print one policy.

## SQL RBAC

Unchanged. `rbacReaderPrefixes` refuses the live policy as a dedicated ACL
(`RBAC ACL contains unmanaged rules`): its extra tokens are `adbc:` patterns,
which are never row prefixes.

## Acceptance

- Unit (`TestSnapshotReaderLiveTables`): the live policy reads each live key the
  read path uses and the default policy reads none; neither policy changes
  access to journals, other workspace values, metadata, managed or source rows;
  the live policy is the default plus `%R~` tokens only; grant writers refuse
  it; the guide lists its tokens. `TestReaderACLCommand` checks the flag.
- Integration (`TestACLLiveTablesReader`, Redis Software, 4x QPF verified): a
  default-policy reader with the source pattern and `+scan` fails with both
  observed errors; a live-policy reader reads `redis_live` and a named live
  schema (a `__key` lookup, a filtered and a full read, a join, `information_schema`)
  with an empty ACL log. Its managed writes are refused at the writer lease;
  live INSERT, UPDATE, DELETE, DROP TABLE and DROP SCHEMA fail with `NOPERM`
  and change no source HASH, registration or index.
