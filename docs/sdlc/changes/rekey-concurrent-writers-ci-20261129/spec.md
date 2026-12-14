# Contract

[Intent](intent.md), [plan](plan.md), [validation](validation.md). November 29, 2026.

## Cause

`ALTER TABLE ... RENAME` has no DML target, so `acquireTableWriteSnapshotMode`
admits it with `admit_catalog`. While its writing pin carries `catalog=true`,
the server's `admit_ingest` returns 0 to every table writer
(`go/snapshot.go`, `admit_ingest` branch). The paused rekey therefore holds the
test's writer in the admission loop for the whole pause.

`rekeyWriterBackpressure` recognized only two other admission conditions: the
8-segment limit and the compactor's install gate. Local instrumentation of four
passing runs showed that every pass ended on the install gate of a background
compaction that was already in its copy phase when the rekey paused, with 4 or 5
source segments. When no compaction is in flight at the pause, as happens on slower
hosts after a compaction has just installed, neither recognized condition can
arise: the writer cannot publish, so neither segments nor the source descriptor
change, and the 5-second wait expires.

## Change

- `rekeyWriterBackpressure` also returns true when the paused rekey's own pin
  (`p:<scope.pin.token>`) is live, writing and catalog-admitted, and an HSCAN of
  the catalog shows no live writing pin with ingest admission for the source
  table. This is the exact `admit_ingest` refusal condition, verified on the
  server rather than assumed.
- `TestSQLRekeyConcurrentWriters` runs two subtests over one body:
  `overlapping_compaction` keeps the original timing, and `no_compaction_in_flight`
  parks the writer at a statement boundary, stops both connections' compactors,
  drains compaction, asserts that no job remains and the source is below the segment
  limit, then releases the writer only after the rekey pauses.

Unchanged: production code, the 5-second wait and other deadlines, the
changed-input 40001 assertion, acknowledged-write, rejected-INSERT,
physical-output and reclamation assertions, and the existing segment-limit and
install-gate checks. No retry, sleep or skip is added.
