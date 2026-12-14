# Intent: caller-stop sweeps for the remaining write paths

Date: 2026-12-09. Base: `780b115d` (main after PR #924). Status: implemented
and locally verified. Requestor: repository user. Author: Claude.
Related: [specification](spec.md), [plan and evidence](plan.md), and the
change it follows up, [managed ALTER and operation cancel status](../managed-write-modes-cancel-status/intent.md)
(PR #924).

## Problem

PRs #921, #923 and #924 made a caller cancel or deadline fail managed Arrow
ingestion, SQL DML, ALTER TABLE and prepared operations with CANCELLED or
TIMEOUT and SQLSTATE `57014`, instead of a bare Go `context.Canceled` or
`context.DeadlineExceeded`. PR #924's record left two follow-ups:

1. Map stopped-caller errors at the snapshot metadata resolver
   (`resolveSnapshotMetadataRead`), instead of at each caller, after auditing
   how callers classify the errors of metadata commands.
2. Sweep the write paths no test covered: live and unmanaged writes, `RENAME
   COLUMN`, SQL `CREATE TEMPORARY TABLE`, `CREATE INDEX`, and the package-level
   APIs `PrepareCopyHashes`, `PrepareAdoptHashes`, `PrepareForeignIndexRefresh`,
   `GetOperationStatus`, `ResumeOperation` and `AbortOperation`.

The documented contract ([cancelling a statement](../../../driver-reference.md#cancelling-a-statement),
[error handling](../../../driver-reference.md#error-handling)) requires
CANCELLED or TIMEOUT with `57014`.

## Desired outcome

Every caller cancel or deadline that stops one of the swept writes or API
calls at any of its Redis commands fails it with CANCELLED/TIMEOUT and
`57014`, or it succeeds if the outcome was already durable, or it reports an
unknown publication outcome without replay. A stopped managed write publishes
nothing; a stopped application-owned write leaves its one row as before or
written. Deterministic sweeps cover these paths and stay in the suite. The
resolver follow-up is either done or replaced by a recorded finding.

## Constraints and exclusions

- Keep `adbc.Error` values, direct native replies, `goredis.Nil` and uncertain
  transport errors as their callers classify them; map only context errors.
- Never retry or replay input or uncertain mutations. Do not weaken
  assertions or add skips. No storage format, fence, lease, admission or
  publication change, and no new server functions.
- Not swept in the first pass: live and unmanaged `replace`/`create`,
  application-owned `CopyHashes`/`AdoptHashes` modes other than managed
  preparation, `RegisterLiveHashes` and the other live administration
  functions, ADBC connection `Open`, and Flex mode.

## Second pass (same day, PR #925)

The user asked whether the remaining gap needed an upstream fix, then asked
for it to be fixed here. The second pass sweeps and fixes live and unmanaged
Arrow `create`, `create_append` and `replace`, the live administration
functions, `Open`, `OpenNativeReader`, `InspectHashes`, `SweepReleased` and
`RefreshForeignIndexes`. It also adds a C-boundary fallback, so a context error
the driver does not map is never UNKNOWN to a C caller. `errorHook` is
unchanged. Still not swept: application-owned `CopyHashes`/`AdoptHashes` modes
other than managed preparation, `CancelLiveHashEvolution` (mapped at its
boundary, but its setup needs an interrupted evolution), and Flex mode.

## Third pass (same day, PR #925)

The user asked for the rest of the sweep. The third pass sweeps the paths the
second pass left: application-owned `CopyHashes`/`AdoptHashes` modes other
than managed preparation, `CancelLiveHashEvolution`, and every sweep in Flex
mode. It fixes what Flex mode found: the Flex probe's permission check, and a
publication refused because the stop released its lease. Both were reported
as IO.
