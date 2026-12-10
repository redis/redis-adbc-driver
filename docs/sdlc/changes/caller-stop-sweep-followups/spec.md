# Specification: caller-stop sweeps for the remaining write paths

Related: [intent](intent.md), [plan and evidence](plan.md).

## Finding: the resolver is not where hooked commands lose the status

The client's error hook (`errorHook`, `go/timeout.go`) replaces the error of
every command whose context is done with that context's bare error
(`transportContextError`), after the snapshot key hook has run. So mapping the
resolver's error to CANCELLED/TIMEOUT cannot change what a hooked metadata
command reports: the error hook overwrites it. This was checked directly. With
the resolver mapping in place and the caller-level wraps of PRs #923 and #924
reverted, temporary Arrow creation and all three ALTER variants still fail
with bare context errors, at the resolver's own commands as well. Only
operation resume passed in that run. It calls the resolver directly, not
through a command.

The callers that use the resolver directly are already covered:
`takeSnapshotOperation` (PR #924), the import capture and spool (the API
boundaries below), sequences (the DML sweep's INSERT allocates an identity
value and passes), and
the publication rebase merge, which only runs under concurrent writers and is
not swept. So this change makes no resolver change. Mapping inside
`errorHook` would cover every command at once. But it would change the error
type every caller sees, and five test files check errors with `errors.Is`
against context errors.
That design decision is left to maintainers (see the plan's follow-ups).

## Change

| Site | Failure before | Fix |
|---|---|---|
| `openConnection` (`go/database.go`), `FT._LIST` Search-module check | a stopped caller became NOT_IMPLEMENTED "the Redis server does not provide the search (RediSearch) module: context canceled" | a context error is mapped with `wrapRedis` (CANCELLED/TIMEOUT, `57014`); other errors keep the NOT_IMPLEMENTED report |
| `sourceIngestError` (`go/ingest.go`), live/unmanaged Arrow source-write errors | a context error became IO, keeping its "stopped after N acknowledged rows" text and detail | a non-ADBC error goes through `wrapErr(StatusIO, …)`, so a context error is CANCELLED/TIMEOUT with `57014`; the message prefix and acknowledged-rows detail are unchanged |
| `CopyHashes` (`go/hashcopy.go`), `AdoptHashes` (`go/adopt.go`), `PrepareForeignIndexRefresh` and `withOperationCatalog` (`GetOperationStatus`, `ResumeOperation`, `AbortOperation`) in `go/snapshot_operation_options.go` | bare context errors from dialing and catalog open (`EXISTS`, `HGET`), source capture (`SCAN`, `HMGET`, `FT.INFO`) and private metadata copies (`FCALL`s) | each maps its returned error with the new `callerStopped` (`go/cancel.go`) |

`callerStopped(err, prefix)` changes only an error that `ctxStatus` reports as
a stopped context and that is not already an `adbc.Error`. It returns
`wrapRedis(err, prefix)` for it. A `SnapshotOperationError` is rebuilt
around the mapped inner error, so its handle is kept. Every other error is
returned as it is. The internal helpers behind these APIs are unchanged, so
their own error classification (direct native refusals, `goredis.Nil`,
uncertain replies) is untouched. `PrepareCopyHashes` and `PrepareAdoptHashes`
call `CopyHashes` and `AdoptHashes`, so they get the mapping before
`operationError` adds the handle.

Callers checked: the CLI (`cmd/redis-adbc` `adopt` and `copy`) prints these
errors and inspects none. No driver code or test compares the errors of these
APIs, `openConnection` or `sourceIngestError` with `context.Canceled` or
`context.DeadlineExceeded`. `live_ingest.go` reads the acknowledged-rows
detail, which is kept.

Test support: `testHookDialed` (`go/database.go`), an atomic pointer that only
tests set. It sees each client that `dial` connects, so the sweep can count
the commands of the package-level APIs, which dial their own connection.

## Acceptance

`go/statement_cancel_points_test.go` extends PR #923's `sweepCallerStops`:

- `run` calls a package-level API with the caller's context instead of a
  statement. While it is set, the sweep installs its hook on every dialed
  client. `setup` prepares each such run before its state is read.
- `sourceWrites` lets a refused application-owned write leave the state
  before or done. These writes are applied in place, so an acknowledged one
  stays applied.

New sweeps, by cancel and by deadline, before every Redis command:

- `TestManagedDDLCallerStopAtEveryCommand`: `RENAME COLUMN` (alternating),
  `CREATE INDEX` on a `NOINDEX` column (`is_indexed` and `pg_indexes`,
  dropped after each success) and SQL `CREATE TEMPORARY TABLE`.
- `TestApplicationOwnedCallerStopAtEveryCommand`: SQL `INSERT`, `UPDATE`,
  `DELETE` and Arrow append of one row on a live table and on an unmanaged
  registration, checked through raw HASH state.
- `TestOperationAPICallerStopAtEveryCommand`: `PrepareCopyHashes`,
  `PrepareAdoptHashes` and `PrepareForeignIndexRefresh` (never publish; a
  successful one is ready; each is retired), `GetOperationStatus`,
  `ResumeOperation` (publishes the two-row copy completely or not at all) and
  `AbortOperation`, each on a fresh prepared copy.

Before the change, live Arrow append and every package-level API fail at the
points recorded in the plan. The managed DDL, live SQL and unmanaged sweeps
already pass.
