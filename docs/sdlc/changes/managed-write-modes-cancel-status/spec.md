# Specification: caller stops in managed ALTER and prepared operations

Related: [intent](intent.md), [plan and evidence](plan.md).

## Cause

The snapshot key hook resolves each `adbc:{meta}:` key before a command runs
(`resolveSnapshotMetadataRead`, `go/snapshot_metadata_cow.go`): it loads the
workspace's metadata root (`HGETALL`), proves the bucket (`HMGET`/`HLEN`/
`ZCARD`/`HGET` pipeline), and for a write copies the bucket and the value into
the private workspace (`FCALL`s), before sending the write itself as an
`FCALL`. The resolver returns go-redis and context errors as they are, so the
command fails with a bare context error when the caller stops during any of
those steps. PR #921 mapped the publication descriptor SET and PR #923
`registerSnapshotTemp`'s SADD, which take this path; two more callers
returned that error unwrapped.

## Change

| Site | Command | Reached by |
|---|---|---|
| `alterSnapshotTable` (`go/snapshot_alter.go`) | descriptor `SET` pipeline (with any dropped index registrations) | every managed ALTER routed there: definition-only, layout-replacing, rekeying `RENAME TO` (`rekeySnapshotTable`), and `CREATE INDEX`'s private re-layout |
| `takeSnapshotOperation` (`go/snapshot_operation.go`) | reload of each changed metadata mapping of the retained plan | operation `resume` (statement action and `ResumeOperation`) |

Each error now passes through `wrapRedis`, as the neighbouring sites already
do. A stopped caller's context error becomes CANCELLED or TIMEOUT with `57014`;
an `adbc.Error` (including the resolver's own "bucket is incomplete" and other
IO diagnostics) passes through unchanged; a native error becomes IO (or its
mapped SQLSTATE) with a short prefix and its original text.

`takeSnapshotOperation` still calls its existing `fail` cleanup (records the
failed takeover and releases its token) before returning the wrapped error, so
the operation stays inspectable and abortable as before.

The resolver itself is unchanged: it runs inside the key hook for every
metadata command, and changing its error type would reach every consumer of
those commands, which this change does not audit (see the plan's follow-ups).

Callers checked: `alterSnapshotTable`'s (`alter.go`, `rekeySnapshotTable`,
`sql_index.go`) and `takeSnapshotOperation`'s (`resumeSnapshotOperation`,
tests) only pass the error up or match its message text, which `wrapRedis`
keeps. None inspects the raw error. `getTable`'s `goredis.Nil` check is on a
different call (`readSnapshotMetadataString`), not affected.

`alterSnapshotTable`'s non-deferred `FT.CREATE` branch is left as it is: the
replacement prefix is claimed just before, so its index is always deferred and
the branch was not reachable from the sweep.

## Acceptance

The sweeps in `go/statement_cancel_points_test.go` reuse PR #923's
`sweepCallerStops`: for each case it stops the caller by cancel, then by
deadline, just before each Redis command of the statement on the store and
execution transport clients (`impl.conn.executionContext(caller)`), until one
execution completes without reaching the stop point. Each stopped execution
must fail with CANCELLED or TIMEOUT and `57014` and leave the target state
unchanged, succeed after its outcome is durable, or report an unknown
publication outcome with the state before or after, never partial. After each
run no admission pin may remain. `callerStopCase` gains an optional `check`,
called after every run with the states and the run's error, for what the
state alone does not show.

- `TestManagedArrowCreateCallerStopAtEveryCommand` gains temporary
  `create_append` (a new temporary table each run) and temporary `replace`
  (two rows before every run, one after a replace).
- `TestManagedAlterCallerStopAtEveryCommand`: `SET DEFAULT` (definition-only),
  `ALTER COLUMN v TYPE BIGINT USING v + 1` (layout-replacing: `SUM(v)` rises
  by the row count) and `RENAME TO` with `adbc.redis.rename_rekey` (the table
  alternates between two names). Its `check` reads the published layout
  (physical prefix, index and lineage): it must change exactly when a
  replacing ALTER published, and stay shared for the definition-only change.
- `TestManagedOperationCallerStopAtEveryCommand`: SQL and Arrow `prepare` (never
  publish; a successful one must be ready; each is retired with an unstopped
  abort, and a final unstopped prepare is resumed to prove it publishes),
  `status` (read-only; never an unknown outcome), `resume` (one row, published
  completely or not at all) and `abort` (aborted, or left open when refused).
  Every operation the sweep made is inspected and retired.

Before the change, the three ALTER variants and `resume` fail at several cancel
and deadline points each (recorded in the plan). Temporary `create_append` and
`replace`, `prepare`, `status` and `abort` already pass on main.
