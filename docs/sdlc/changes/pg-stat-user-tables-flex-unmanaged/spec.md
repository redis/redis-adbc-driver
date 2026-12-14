# Spec

2026-12-04. See [intent](intent.md), [plan](plan.md) and [validation](validation.md).

## Counting rule

`statUserTableRows` (`go/pgcatalog.go`) computes each listed table's
`n_live_tup`:

1. A managed snapshot table (`snapshotRelation`): `store.snapshotVisibleRows`,
   unchanged from #856, in both modes.
2. Otherwise, in Flex mode: `scanRowCount`.
3. Otherwise, on RAM: the existing
   `FT.AGGREGATE <index> * GROUPBY 0 REDUCE COUNT 0 AS n` with the table's row
   filter.

Flex mode never aggregates in the index (#830), so rule 2 covers every table
kind that reaches it rather than naming unmanaged tables.

## scanRowCount

`scanRowCount` reads the pages that `SELECT count(*) FROM <table>` reads when the
driver counts rows (`driverAggregate`). It plans the unfiltered WHERE clause
with `planWhere(ctx, nil, m, nil)`, passes it to `scanPages` with an empty
column set, and adds up the rows of each page.

For an unmanaged table in Flex mode, `openScan` resolves that scan through
`flexUnmanagedScan`, the reader `count(*)` uses there:

- SCAN `TYPE hash` under each registered prefix, deduplicating keys and, for an
  adoption, dropping nested keys;
- one singleton `FT.SEARCH <index> * INKEYS 1 <key> LIMIT 0 0` per candidate,
  with the 8 MiB miss check (`flexInkeysMisses`) for keys INKEYS doesn't match;
- HGETALL of each member; a HASH that vanished or changed type before that read
  isn't counted, as `count(*)` doesn't count it;
- the registration's index and catalog-lease checks before and after each page.

The view inherits that read's permissions (SCAN, FT.SEARCH, FT.INFO, FCALL_RO
for misses, HGETALL) and cost: every source key is scanned and every member
HASH is read on each query of the view. A temporary table in Flex mode gets the
scan its own `count(*)` opens.

## Live tables

None reach rule 2: Flex mode refuses `adbc.redis.live_tables`, and without it
no live table is listed. See [intent](intent.md#live-tables).

## Acceptance

- `TestSnapshotStatUserTablesUnmanagedIndexCount`: an unmanaged registration
  over three application HASHes and a two-segment managed table report
  `it_stat_app|3` and `it_stat_managed|4`. In Flex mode the query sends no
  FT.AGGREGATE, at least one SCAN and at least three FT.SEARCH. On RAM it sends
  one FT.AGGREGATE. Before the fix it failed in Flex mode with the refusal; it
  previously asserted that refusal and skipped.
- `TestSQLStatUserTablesFlexTempTable` (Flex mode only): a temporary table with
  two INSERTs and a DELETE reports 3, matching `count(*)`, with no FT.AGGREGATE.
  Before the fix it failed with the refusal.
- `TestSQLStatUserTablesVisibleRows` and the neighboring catalog tests still
  pass in both modes.
- `gofmt -l`, `go vet ./...` and the unit-only pass are clean.
