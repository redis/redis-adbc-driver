# Intent: refuse new `pg_` schema names

Date: 2026-12-09. Source: `main` `be4a893e` plus this working-tree change.
Requestor: the repository owner, through a Claude session that found the gap
while documenting reserved schema names for `doctor --mode`. Implementation:
Claude. Status: implemented locally, not reviewed or released. See
[spec](spec.md), [plan](plan.md) and [validation](validation.md).

## Problem

PostgreSQL reserves schema names beginning with `pg_` for system schemas:
`CREATE SCHEMA pg_x` fails with SQLSTATE `42939` (`unacceptable schema name
"pg_x"`, detail `The prefix "pg_" is reserved for system schemas.`). On Redis
Software 8.8 the driver accepted `CREATE SCHEMA pg_x` and `CREATE SCHEMA
pg_temp_x` on a default connection. Creating a table, `CREATE TABLE … AS`,
view, sequence, materialized view or Arrow ingestion in a `pg_` schema that did
not exist also added the name implicitly. Live schemas already refused the
prefix, without a SQLSTATE, so the managed and live paths disagreed.
`pg_catalog`, `pg_temp` and `pg_temp_<digits>` were refused with other
messages and no SQLSTATE.

## Outcome wanted

- Every statement that would add a new `pg_` schema name, in any catalog and
  with or without `IF NOT EXISTS`, fails with SQLSTATE `42939` (ADBC
  `INVALID_ARGUMENT`) and PostgreSQL's message, before it writes anything.
- Live `CREATE SCHEMA` and `ALTER SCHEMA … RENAME TO` report the same refusal.
- A `pg_` schema that an earlier release created stays readable, writable and
  droppable.

## Exclusions

- No migration or renaming of existing `pg_` schemas, and no option to allow
  the prefix (PostgreSQL's `allow_system_table_mods` has no equivalent).
- Managed `ALTER SCHEMA … RENAME TO` stays unsupported (`0A000`); it creates
  nothing, so it needs no new check.
- `SET search_path`, `SetCurrentDbSchema` and `adbc.redis.default_schema` do not
  create schemas and are unchanged.
- This does not imply full PostgreSQL compatibility for schema DDL.
