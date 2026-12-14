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

## Second pass: the remaining paths and the C boundary

Asked whether an upstream fix was needed, the answer was no. go-redis returns
context errors correctly, `errorHook` is this driver's code, and SQLSTATE
`57014` is this driver's choice. The user then asked for the rest to be fixed
in the driver. `errorHook` stays as it is: cancellation, close and
uncertain-outcome classification depend on the error type it returns.

| Site | Failure before | Fix |
|---|---|---|
| `errToAdbcErr` (`go/pkg/driver.go`, local patch) | any error that is not an `adbc.Error` reached a C caller as UNKNOWN, a context error included | a context error is CANCELLED or TIMEOUT with `57014` and the same message; `adbc.Error` values and other errors are unchanged |
| `unmanagedReplaceProgress.failure` (`go/unmanaged_replace.go`), live and unmanaged Arrow replace | a non-ADBC error, a stopped caller included, became IO | goes through `wrapErr(StatusIO, …)`; phase, acknowledged deletes/rows and current-outcome details are unchanged |
| `attempted` in `executeUnmanagedSourceIngest` (`go/unmanaged_ingest_source.go`), unmanaged create/create_append after `FT.CREATE` | the same IO relabeling | the same `wrapErr` mapping; its message is unchanged |
| `createLiveRegistration` (`go/live_create.go`), a failed index check with a failed withdrawal | the two errors joined as IO | if the first error is a stopped caller (`callerStopStatus`), CANCELLED/TIMEOUT with `57014`; the joined message, which says the registration may remain building, is unchanged |
| `snapshotImportSpool.apply` (`go/snapshot_import_spool.go`) | a failed `ZCARD`, a stopped caller included, was reported as IO "import journal directory is incomplete" | a command error is mapped with `wrapRedis`; only a wrong count is "incomplete" |
| `databaseImpl.Open`, `OpenNativeReader`, `InspectHashes`, `SweepReleased`, `RefreshForeignIndexes`, `RegisterLiveHashes`, `ResumeLiveHashesInSchema`, `UnregisterLiveHashesInSchema`, `EvolveLiveHashes`, `CancelLiveHashEvolutionInSchema` | bare context errors from dialing (`HELLO`, `CLIENT`), catalog and registry reads and fenced `FCALL`s | each maps its returned error with `callerStopped`; the non-schema wrappers call these |

`callerStopStatus(err)` (`go/cancel.go`) reports CANCELLED or TIMEOUT for a
context error or for an `adbc.Error` with that status. No error type changes
inside the driver. Mapping happens only where an error leaves a builder or a
public API.

New sweeps:

- `TestApplicationOwnedCreateReplaceCallerStopAtEveryCommand`: Arrow `create`,
  `create_append` of a new table and `replace`, on live tables and unmanaged
  registrations. Each run has its own table, prefix and index, because a stopped
  live creation can keep a building registration that unregister refuses by
  design. A new `stoppedState` rule accepts only the steps completed, in order:
  - creation: index, then registration, then the row;
  - replacement: guarded deletes, then index reset, then the new rows. Never the
    old row beside the new one, and never the index reset while the old row remains.
- `TestPackageAPICallerStopAtEveryCommand`: `Open`, `OpenNativeReader`,
  `InspectHashes`, `SweepReleased` (preview), `RefreshForeignIndexes`, and
  `RegisterLiveHashes`, `ResumeLiveHashes`, `EvolveLiveHashes` and
  `UnregisterLiveHashes`, each live run on a fresh registration.
- `TestBoundaryReportsBareContextErrors` and `TestBoundaryKeepsOtherErrors`
  (`go/pkg`, `driverlib` tag): they call `errToAdbcErr` through a small cgo
  helper (`go/pkg/error_report.go`), because `_test.go` files cannot use cgo.

## Third pass: the last unswept paths and Flex mode

New sweeps and cases, on the default (RAM) fixture:

- `TestHashCopyAdoptCallerStopAtEveryCommand` sweeps direct (not prepared)
  `CopyHashes` in `create`, `append`, `replace` and `create_append` mode, and
  `AdoptHashes` in managed and unmanaged mode.
  - Each copy publishes its complete input or nothing.
  - An unmanaged registration is either made or not.
  - The source HASHes and the application index never change.
  - It passed on its first run on RAM: the boundary wraps of the second pass
    cover these.
- `TestPackageAPICallerStopAtEveryCommand/cancel_live_evolution` sweeps
  `CancelLiveHashEvolution`.
  - Each run stages a transition as an interrupted evolution leaves it: an
    `evolving` record plus its created candidate index, as in
    `TestLiveEvolutionResumeCancelAndIdentity`.
  - A stopped cancel leaves the registration evolving, aborting or ready with
    its old columns.
  - With the second pass's wrap removed for one run, it failed with bare
    context errors at the dial and registry reads.
- The live cases of the API sweep first assert Flex mode's refusal of live
  tables and skip, as the other live tests do.

Flex mode runs every sweep with `REDIS_SNAPSHOT_FLEX=true` against a dedicated
`flex-setup.sh` fixture (see the plan). It found two driver defects:

| Site | Before | After |
|---|---|---|
| `configureSearch` (`flex.go`), the Flex probe's permission check at connection open | IO "Flex capability probe permission check for … failed: context canceled" | CANCELLED/TIMEOUT, `57014`, naming the probe. Other check errors stay IO. Nothing was created and the check is not resent, as before. |
| `publishPreparedSnapshot` (`snapshot.go`), a publication the server refuses (reply other than 1, 0 or -4) | IO "snapshot write lease expired before publication" | The caller's stop when its context is done; otherwise unchanged. |

The second row is a race, seen once in the Flex sweep (`AdoptHashes` managed,
deadline at the publication `FCALL`). The pin heartbeat watches the caller's
context and, on a stop, releases the write lease. When that release reaches
Redis before the publication, the script refuses with -1. That refusal is
definite: nothing was published, and the outcome is not uncertain. So the
caller gets the stop. A transport error at publication still resolves the
durable outcome first, as before, and an unknown outcome is still IO.

Flex mode refuses `ALTER TABLE` (other than a rekeying rename) and `CREATE
INDEX`. The `definition_only` and `rewrite` ALTER sweeps and the
`rename_column` and `create_index` DDL sweeps now run their statement once on
Flex, assert that refusal (NotImplemented, `0A000`) and an unchanged state,
and skip. Live tables and foreign indexes are refused there too, and their
subtests assert that refusal.

Captures:

- `TestFlexProbeCheckCallerStop` (unit, no Redis): a wrapped
  `context.Canceled` or `context.DeadlineExceeded` from the permission check.
  It failed before the fix with IO.
- `TestSnapshotPublicationAfterCallerStop` (snapshot suite): a hook cancels the
  caller at the publication command and holds it until the heartbeat has
  released the lease, then sends it. It failed before the fix with the IO
  lease error, and it checks that nothing was published.
