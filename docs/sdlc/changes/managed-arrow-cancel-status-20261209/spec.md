# Specification: CANCELLED/TIMEOUT for stopped managed Arrow ingestion

Date: 2026-12-09. Base: `634a5d5f`. Status: implemented and locally verified.
Requestor: Albert Wong. Author: Claude.
Related: [intent](intent.md), [plan and evidence](plan.md).

## Root cause

Execution clients classify a command that fails after its context is done as
the context error itself (`transportContextError` in `go/timeout.go`), and
`wrapRedis`/`wrapErr` turn that into CANCELLED or TIMEOUT with `57014`. Eight
returns in six managed snapshot helpers on the Arrow ingestion path passed the
error on without that wrapping, so a caller stop at those commands reached
`ExecuteUpdate` as a bare `context.Canceled` or `context.DeadlineExceeded`:

| Helper (file) | Command | Reached by |
|-|-|-|
| `prepareSnapshotDelta` (`snapshot_delta.go`) | private descriptor SET pipeline, including the metadata copy-on-write its key resolution runs | append and replace, before input is read |
| `ownedSequences` (`sequence.go`) | SSCAN of the schema's sequences, and its key resolution | replace, dropping the old table |
| `snapshotDirtyTables` (`snapshot_metadata_cow.go`) | GET of each private descriptor | publication |
| `rebuildSnapshotTableIndexes` (`snapshot.go`) | final-index descriptor SET pipeline | publication |
| `validateSnapshotTables` (`snapshot.go`) | readiness wait between FT.INFO polls; validated row-count SET; Flex index GC wait | publication |
| `pruneSnapshotMetadata` (`snapshot_metadata_cow.go`) | metadata prune FCALL | publication after replace |

Which command a 50 ms caller stop lands on depends on runner speed, hence the
intermittent CI failure.

## Contract

- A caller cancel or deadline that stops a managed Arrow ingestion fails it with
  CANCELLED or TIMEOUT and SQLSTATE `57014`, wherever it lands.
- An unknown publication outcome keeps `snapshot publication outcome is unknown`
  (IO). `wrapRedis` returns existing `adbc.Error` values unchanged, so no
  indeterminate diagnostic is replaced.
- A stop that arrives after the outcome is durable may still return success.
- Managed failures publish nothing; private work is aborted as before. Nothing
  is retried or replayed.

## Implementation boundaries

Wrap the listed returns with `wrapRedis` (the readiness wait uses
`cancelled(ctx)`, as admission does), each with a short context message. Other
Redis errors from these commands become IO ADBC errors that keep the native
message text. No caller of these helpers inspects the native error type.
`awaitFlexIndexGCCycle` keeps returning the bare context error that its unit
test asserts; its caller maps it.

## Regression design

`TestManagedArrowCallerStopAtEveryCommand` (`go/statement_cancel_points_test.go`)
runs one managed append and one managed replace repeatedly. On run *k* a test
hook stops the caller just before the statement's *k*-th Redis command or
pipeline, counting only commands on contexts derived from that caller. It
continues until a run completes without reaching the stop point, so every
command of the statement has been a stop point. The cancel pass calls
`cancel`. The deadline pass uses a caller context whose deadline expires at that
command (`Err` is `context.DeadlineExceeded`), with `AfterFunc` so derived
contexts stop synchronously. Each run requires CANCELLED/TIMEOUT with `57014`,
an unknown-outcome IO error, or a durable success, and checks the committed
row count and that no admission pin remains. The existing timer-based
`caller_cancel`/`caller_deadline` subtests are unchanged.

## Measurable checks

The regression fails before the fix and passes after it, the statement-timeout
tests pass repeatedly under `-race` on a verified 4x QPF Redis Software
fixture, and CI snapshot shards 0 (which holds `TestManagedStatementTimeoutArrow`)
and 3 (which holds the new test) pass, along with the unit-only pass, gofmt
and go vet.
