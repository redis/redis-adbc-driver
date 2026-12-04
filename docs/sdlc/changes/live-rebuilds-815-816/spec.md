# Specification

Date: 2026-12-04. Source base: `17573a06`. Author: Claude. See [intent](intent.md)
and [plan](plan.md). User documentation:
[live HASH tables](../../../live-hash-tables.md#consistency-and-schema).

## Managed writes read live sources (#815)

`liveTable()` refuses a live table inside a managed write scope unless the
lookup is a FROM item. FROM-item binding (`resolveFromItem`) marks its context as
a source read (`liveSourceRead`); every other lookup in a write scope keeps the
`managed writes cannot access live tables` refusal, so live tables never become
targets of managed DDL or DML (CREATE INDEX, COMMENT ON, ALTER, managed INSERT,
UPDATE, DELETE or TRUNCATE).

The live rows are read through the existing live scan paths, as they are when
the statement runs. The managed output publishes through the ordinary statement
workspace, atomically. This covers `CREATE TABLE … AS SELECT` (managed and
temporary), `INSERT … SELECT`, MERGE sources, `UPDATE … FROM`,
`CREATE VIEW` (views store definitions and read current live rows on each
query) and materialized views (populate and REFRESH). Shared read snapshots keep
refusing live tables, including through a managed view.

## Live writes read managed and temporary sources (#816)

Live writes still run on the isolated live execution store, which resolves only
live tables. Its refusal of other tables becomes a typed
`liveManagedSourceError`. The live executor's `loadTable` resolves such a FROM
item through `liveManagedSources`:

- On the first managed source of the statement, it acquires one ordinary read
  snapshot pin (and refreshes temporary metadata into it). Every managed and
  temporary source of the statement reads under that pin.
- Each source is read once with `SELECT *` on a copy of the parent executor and
  held in memory as a relation; repeated references reuse it.
- At most 100,000 rows per statement are read this way (SQLSTATE 54000 beyond
  that). Predicates are not pushed into the read.
- The pin is released when the statement finishes, including on errors.

This applies to live INSERT … SELECT, UPDATE, DELETE, MERGE and live
`CREATE TABLE … AS SELECT`. Other isolated-store lookups (such as Arrow live
appends) keep the refusal.

## Live TRUNCATE (#816)

`TRUNCATE` is routed with live DDL. If any named table is live, every named
table must be live (otherwise 0A000, before any deletion). All registrations are
resolved first and deduplicated by prefix. For each table:

- SCAN the prefix with `TYPE hash` and keep keys directly under it (as live rows
  are defined); nested-collection and non-HASH keys stay.
- Delete in pipelined batches of 128, with a cancellation and registration
  identity check before each batch, using the existing type-checked delete
  function of live DELETE (no new Redis Function). Each command is non-replaying.
- Count acknowledged deletions. An error or uncertain reply stops the statement
  without resending; the error reports the acknowledged count as a lower bound.
- Check registration identity again at the end.

Registrations and indexes stay. `RESTART IDENTITY` has no effect. TRUNCATE is not
atomic: application writes can interleave, and a failure can leave earlier
batches deleted.

## Default live prefixes (#816)

A SQL-created live table without `WITH (prefix = …)` gets
`<schema>:<table>-<id>:`, with both parts escaped as before and `<id>` eight
lower-case hexadecimal characters from a random UUID. Every default prefix, new
or from before this change (`<schema>:<table>:`), has exactly two unescaped `:`
and ends with `:`, so two different default prefixes never cover each other. A
random collision with a used prefix is still refused by the existing empty-prefix
check. Existing registrations keep their stored prefixes.
`information_schema.tables.key_prefix` reports the prefix.

## Views in live schemas (#816)

Creating a managed table, view, sequence or import in `redis_live` now fails with
`schema "redis_live" holds live tables; …`, as named live schemas already did,
instead of `read-only`.

## Measurable checks

- Each statement in the issues' reproductions succeeds or fails with an error
  naming the actual restriction.
- Three consecutive rebuilds leave only the current table's HASHes, under the
  current table's prefix, with three distinct prefixes.
- Existing live, MERGE, schema, temporary, view, truncate, unmanaged and shared
  snapshot suites pass on Redis Software with verified 4x QPF.
