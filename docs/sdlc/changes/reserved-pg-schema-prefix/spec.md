# Spec: refuse new `pg_` schema names

Date: 2026-12-09. Status: implemented locally, not reviewed. See
[intent](intent.md), [plan](plan.md) and [validation](validation.md).

## Contract

- **Name rule.** A schema name is reserved when its logical name (without the
  internal catalog encoding) begins with lower-case `pg_`. As in PostgreSQL the
  test is case-sensitive: an unquoted `PG_x` folds to `pg_x` and is reserved,
  while a quoted `"PG_x"` is not.
- **Refusal.** SQLSTATE `42939` (`reserved_name`), ADBC `INVALID_ARGUMENT`,
  message `unacceptable schema name "<name>": the prefix "pg_" is reserved for
  system schemas`.
- **CREATE SCHEMA.** Refused before any Redis command, in every catalog, with
  or without `IF NOT EXISTS`. As in PostgreSQL the name is checked before an
  existing schema, so `IF NOT EXISTS` does not accept `pg_catalog`, `pg_temp` or
  an existing `pg_` schema. **Behavior change:** `pg_catalog` was refused as
  read-only and `pg_temp`/`pg_temp_<digits>` as reserved for temporary objects,
  without a SQLSTATE; they now report this refusal. `DROP SCHEMA pg_catalog`
  is still refused as read-only.
- **Implicit creation.** `CREATE TABLE` (including `IF NOT EXISTS` and `AS`),
  `CREATE [OR REPLACE] VIEW`, `CREATE SEQUENCE`, `CREATE MATERIALIZED VIEW`,
  Arrow ingestion that creates a table (`create`, `create_append`, `replace`)
  and unmanaged registrations add their schema name. They are refused when the
  schema is a reserved name that does not exist. The existence check reads the
  statement's snapshot and runs only for `pg_` names, so other names send no
  extra command. The connection's own temporary schema is exempt: `CREATE
  TABLE pg_temp.t` still creates a temporary table. PostgreSQL never creates a
  schema implicitly and reports `3F000` for any missing schema; the driver adds
  missing names for other schemas, so it reports `42939` for these.
- **Live schemas.** `validLiveSchemaName` returns the same refusal for `pg_`
  names, so live `CREATE SCHEMA` and `ALTER SCHEMA … RENAME TO pg_…` report
  `42939`. Its other reserved names keep their message.
- **Existing `pg_` schemas.** A schema that an earlier release created keeps
  working: tables, views, sequences and Arrow tables can be created and read in
  it, and `DROP SCHEMA [… CASCADE]` drops it. Once dropped, its name is new and
  refused again.
- **Not changed.** `DROP … IF EXISTS` of objects in a missing `pg_` schema stays
  a no-op. Managed `ALTER SCHEMA … RENAME TO` stays `0A000`.

## Implementation boundaries

- `go/catalog.go`: `refuseSystemSchemaName` (the rule and error) and
  `store.refuseImplicitSystemSchema` (the existence check).
- `go/store.go`: `createSchema` applies the rule first; `createTable` applies
  the implicit check after `checkWritableSchema`.
- `go/view.go` (`putView`), `go/sequence.go` (CREATE only) and
  `go/unmanaged.go` (`registerUnmanagedExpected`) apply the implicit check.
- `go/exec.go`: the non-default catalog check leaves `pg_catalog` and
  temporary names to `createSchema`, so they report `42939` there too.
- `go/live_schema.go`: `validLiveSchemaName` uses the shared rule.
- `go/sqlstate.go`: `stateReservedName`.

## Risks

- A client script that ran `CREATE SCHEMA IF NOT EXISTS pg_x` against a
  catalog that already holds `pg_x` now fails. This matches PostgreSQL; the
  schema and its objects remain usable without that statement.
- Code matching the old `pg_catalog` "read-only" or `pg_temp` "reserved for
  temporary tables and views" CREATE SCHEMA messages sees the new message. Both
  still contain "reserved" or report `INVALID_ARGUMENT`.
