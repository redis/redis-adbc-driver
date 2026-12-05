# Specification

Date: 2026-12-04. Source base: `ad721b72`. Author: Claude. See [intent](intent.md)
and [plan](plan.md). User documentation:
[when indexes are registered](../../../driver-reference.md#when-indexes-are-registered).

## Driver indexes are never foreign (#812)

`driverIndexName` covers snapshot data indexes, live-table indexes and Flex
detection probes. A probe is exactly `adbc:flex-probe:` followed by a canonical
lower-case UUID, the spelling `flexProbeName` produces; other names under that
prefix remain application indexes. `foreignNames` (listing) and
`inspectForeign` (the per-index read behind `foreignTable`) both skip driver
indexes, so neither discovery nor a direct `redis_foreign."adbc:flex-probe:…"`
reference reaches one.

## Vanished indexes (#812)

`inspectForeign` reads `FT.INFO` once, samples with `FT.SEARCH NOCONTENT`, and
returns the inferred table with the index definition it read (registration no
longer sends a second `FT.INFO`). It returns `errNoForeignIndex` only on a
decided outcome: a driver index, an index that is not a HASH index or the
driver's own, or a **direct** native unknown-index reply (`indexMissing`). A
wrapped, joined or transport error stays an error, as the repository's
missing-proof rule requires.

`registerForeign` registers or imports one index and reports `false` with no
error for `errNoForeignIndex`. Discovery at open skips such an index. Explicit
refresh marks it absent, so the existing removal loop deletes its old
registration.

`ensureForeign` (open and reference discovery) registers an index that has no
registration under the caller's catalog pin. If the attempt fails, a fresh pin
that now shows a registration (another connection won the race), or a direct
native reply that the index does not exist, ends the attempt without error.
Nothing is resent; an undecided failure is returned.

## Other-mode registrations (#811)

Discovery at open no longer compares modes: an index that already has a
registration, in either mode, is left as it is. `executor.loadTable` (reads and
DML targets) fails a statement that names a `redis_foreign` table registered in
the other mode, when `foreign_indexes` is enabled:
`foreign table "<name>" ownership mode differs: it is registered in <mode> mode,
not this connection's <mode> mode; explicitly DROP its registration before
changing modes` (`InvalidState`). `DROP TABLE` resolves metadata separately, so
an unmanaged registration can still be dropped from either mode. Metadata
listings include such tables.

## `adbc.redis.foreign_indexes_discovery` (#811)

Database and connection option; values `open` (default, also for an empty
value), `reference`, `existing`; anything else is `InvalidArgument`. The
connection inherits the database value; the connection option applies the
next time `foreign_indexes` is enabled or a statement runs, and is refused under
a shared read view like the other foreign options.

- `open`: unchanged: `openConnection` and `SetOption(foreign_indexes=true)` run
  discovery over every index.
- `reference`: neither runs discovery. Before taking the catalog pin it executes
  under, each entry point collects the `redis_foreign` tables it names and calls
  `registerReferencedForeign`, which runs `ensureForeign` for each under one
  catalog pin of its own, so the execution pin sees the registrations:
  - SQL: `run` (ExecuteQuery/ExecuteUpdate), `ExecuteSchema`,
    `GetParameterSchema` and partition planning. `foreignReferences` walks the
    parsed statements' exported AST fields by reflection (unexported fields hold
    execution caches such as planned subqueries), resolves every `TableName`
    with `executor.resolveTable` (current catalog and schema, temporary objects),
    and keeps those in `redis_foreign`. It skips `DROP TABLE`, `DROP VIEW` and
    `DROP MATERIALIZED VIEW` statements and unqualified names that match a `WITH`
    query of the script. A script that does not parse registers nothing.
  - `GetTableSchema` with a name that resolves to `redis_foreign`.
  - Arrow ingestion in append or create_append mode whose target resolves to
    `redis_foreign`.
  Registration is skipped for restricted readers, under a shared read view, and
  when the store has no snapshot catalog; a name that is not an application
  index registers nothing, and execution then reports the missing table.
- `existing`: no discovery at open, on enable or on reference.

Explicit refresh is unaffected by the option. Flex mode keeps refusing managed
foreign copies in every mode.

## Acceptance

- A probe-shaped index is never listed or registered; an application index
  named `adbc:flex-probe:app` still is (`TestForeignDiscoverySkipsFlexProbeIndexes`).
- Enabling discovery succeeds when an index is dropped before its `FT.INFO` or
  sample; refresh removes the registration of such an index
  (`TestForeignDiscoverySkipsVanishedIndexes`).
- Foreign-index opens while other connections probe have no failures and leave
  no probe registration (`TestForeignDiscoveryDuringConcurrentFlexProbes`).
- An unmanaged-mode database open succeeds beside a managed copy, and the
  reverse; statements that name the other-mode table fail, others work
  (`TestForeignDiscoveryLeavesOtherModeRegistrations`,
  `TestForeignDiscoveryReferenceOtherMode`).
- `reference` registers exactly the named tables through SELECT, subqueries,
  `GetTableSchema`, `ExecuteSchema` and the current schema, and nothing for DROP,
  WITH names or missing indexes; reading a registered table publishes nothing
  (`TestForeignDiscoveryReference`).
- `existing` publishes no catalog generation (`TestForeignDiscoveryExisting`).
- Reference collection, probe names and option parsing have unit tests
  (`go/foreign_discovery_test.go`).
