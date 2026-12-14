# Intent

2026-12-09. Requested by the repository owner, through the session that ran the
doctor-table-modes restricted-user ACL matrices, on `main` `5349bccc`. See
[spec](spec.md), [plan](plan.md) and [validation](validation.md).

## Problem

A read-only live reader (`%R~adbc:{meta}:live:1:*`, read access to the source
pattern and `+scan`) on Redis Software 8.8, RAM and OSS Cluster API, had every
live write refused with a direct `NOPERM No permissions to access a key`, and the
source HASHes were unchanged. The driver still reported each refusal as an
uncertain outcome with ADBC status `IO` and no SQLSTATE:

- `live UPDATE outcome is uncertain; earlier row changes may have applied`
- `live DELETE outcome is uncertain; earlier row changes may have applied`
- `live registration outcome uncertain; inspect before retrying`, for SQL
  `CREATE TABLE` and Arrow `create`

An application cannot tell such a refusal from a lost reply, so it has to
inspect source data before every retry even when nothing was written.

## Desired outcome

- When Redis refuses a live row write's or registration's FCALL with its own ACL
  check, before the function runs, the error is a definite permission refusal:
  SQLSTATE 42501 (insufficient_privilege), ADBC `UNAUTHORIZED`, saying that the
  row is unchanged or that nothing was registered.
- Row errors keep "earlier row changes may have applied", because a statement
  writes its rows one at a time and MERGE applies updates before deletes.
- Every other reply, including an ACL failure inside a running function and a
  wrapped or joined error, stays uncertain.

## Exclusions

- Nothing is retried, replayed or resent.
- Other live error paths (publication, withdrawal, removal, Arrow append rows,
  INSERT) and the shared Arrow ingest error prefix are unchanged.
- The Permissions section of `docs/live-hash-tables.md` arrived with #930
  (doctor-table-modes), merged into this branch from `main` `be4a893e`. Only its
  read-only-user sentences about these messages change; that change's
  validation record keeps the messages observed before this fix.
