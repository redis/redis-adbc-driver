# Intent

Requested 2026-12-09 by the repository owner, from the validation of
`python -m adbc_driver_redis doctor --mode` with restricted users
([doctor-table-modes](../doctor-table-modes/intent.md), #930). Base: main
`be4a893e`. Author: Claude. Status: implemented and verified on Redis Software
8.8, nothing committed; human review pending. See [spec](spec.md),
[plan](plan.md), [validation](validation.md).

## Problem

`redis-adbc reader-acl` prints the policy for a restricted snapshot reader. It
grants no key that live HASH tables need. On Redis Software 8.8 a reader with
that policy, plus the application's source pattern and `+scan`, failed every
statement on a live table in `redis_live` with:

    failed to read live registration: NOPERM

and every statement on a table in a named live schema with:

    snapshot metadata object unavailable: NOPERM

They worked only after an administrator added `%R~adbc:{meta}:live:1:*` (the
live registrations) and `%R~adbc:{meta}:snapshot:17:workspace:*:live_schemas`
(the live schema name map, a snapshot metadata object). The
[permissions guide](../../../live-hash-tables.md#permissions) said that
`reader-acl` "does not yet generate" the second.

## Outcome wanted

- The generated policy can read live tables in `redis_live` and in named live
  schemas, once the administrator adds the source pattern and `+scan`, which the
  policy cannot know.
- The Go generator and the Python fixture helper print the same policy.
- A reader's writes stay refused and change nothing.
- The guide and the driver reference describe the grants.

## Decision: an explicit option, not the default

The grants expose only definitions (prefixes, columns, index names, schema
IDs), no row values, so either choice is safe. They go behind
`reader-acl -live-tables` because:

- **The default policy is also the SQL RBAC baseline.** Grant writers accept a
  dedicated ACL only if it equals a known baseline plus row prefixes. Changing
  the default would add a third accepted baseline and another re-provisioning
  note, for no capability: GRANT refuses live tables, and the source pattern and
  `+scan` a live read needs would make the ACL unmanaged anyway.
- **Live provisioning is already a separate, explicit step.** The grants never
  suffice alone; the administrator must add the application's pattern and
  `+scan`. A flag at that step costs nothing.
- **Least privilege.** Readers of managed tables don't learn the application's
  live source prefixes or column names. Live tables are opt-in
  (`adbc.redis.live_tables`); so are their reader grants.

`+scan` stays out of the option: on the fixture, a reader with it listed every
key name in the database through `SCAN`, not only its pattern's keys. That
exposure is the administrator's choice.

## Exclusions

- No change to the SQL RBAC baselines, grant writers or the ledger.
- No change to live read or write paths, their errors (#929 changes the UPDATE,
  DELETE and creation refusal messages) or the doctor.
- No Redis Cloud or OSS provisioning recipe beyond the existing docs.
