# Spec

2026-12-09; see [intent](intent.md), [plan](plan.md) and [validation](validation.md).

## Why a direct NOPERM proves nothing ran

Redis checks a command's ACL before running it. For FCALL that is the `fcall`
command permission and read and write access to every declared key (FCALL's key
specification assumes read-write). A refusal at that check is a direct reply in
one of these exact forms (Redis 8.8):

- `NOPERM No permissions to access a key`
- `NOPERM User <name> has no permissions to run the 'fcall' command`
  (`NOPERM this user has no permissions to run the 'fcall' command` is accepted
  too, as `unmanaged_projection_read.go` accepts it for HMGET)

An ACL failure inside a function body, after earlier calls in it may have
written, is instead `ERR ACL failure in script: … script: <function>, on
@user_function:<line>.`. A throwaway OSS Redis 8.8 container showed both forms,
and that an in-function failure after an `HSET` leaves that write applied (see
[validation](validation.md)). None of the five functions involved returns a
`NOPERM` error_reply of its own, and the exact-text match excludes any that do.

Each call site sends one FCALL with `once` (never retried). The registration
reservation is the first write of SQL `CREATE TABLE`, Arrow `create` /
`create_append` creation and `redis-adbc live register`; each UPDATE or DELETE
row write is one FCALL whose earlier rows were acknowledged before it was sent.

## Changes

- `go/live_acl_refusal.go`: `liveFCALLRefused` accepts only a direct native error
  (a type assertion, not `errors.As`) whose text is one of the forms above.
  `liveRefused` makes it `stateErrorf("42501", …)` with the native reply kept in
  the message.
- `go/live.go` `updateLiveRows` and `deleteLiveKeys`:
  `live UPDATE|DELETE refused by Redis ACL before it ran; this row is unchanged;
  earlier row changes may have applied: <reply>`.
- `go/live_create_claim.go` `reserveLiveCreation`:
  `live registration refused by Redis ACL before it ran; no registration or prefix
  claim was written: <reply>`.
- `go/live_ingest.go` `reserveLive` (both registries):
  `live registration refused by Redis ACL before it ran; no registration was
  written: <reply>`.
- `go/sqlstate.go`: `statePermissionDenied = "42501"`, also used by `stateStatus`.
- `docs/live-hash-tables.md#consistency-and-schema`: one sentence on the refusal.
- `docs/live-hash-tables.md#permissions`: the read-only-user paragraph. MERGE
  writes updates (`updateLiveRows`), then deletes (`deleteLiveKeys`), then
  inserts (`go/adopt_write.go`, unchanged), so a reader's MERGE refused at an
  update or delete gets the definite error and an insert-only MERGE keeps
  `failed to insert adopted row: NOPERM`. `live evolve` is unchanged.

Arrow ingestion keeps its shared `live Arrow write stopped after 0 acknowledged
rows; …` prefix; the status and SQLSTATE come from the inner refusal.
