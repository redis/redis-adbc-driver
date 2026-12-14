# Spec

2026-12-07; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Baselines

- Current reader baseline (`rbacReaderACL`, printed by `reader-acl`): the
  previous one with `+cluster|shards +cluster|slots +command` right after
  `+memory|usage`, before the key patterns and selectors.
- Legacy baseline (`rbacLegacyReaderACL`): the previous string, unchanged.
- Neither is a prefix of the other, so a dedicated ACL parses with at most one.
  A topology command anywhere else, or any other extra rule, is still
  `RBAC ACL contains unmanaged rules`.

## Grant writers

- `readRole` parses the ACL with the current baseline, then the legacy one
  (`rbacReaderPrefixes`), and records which (`rbacACL.Base`).
- `runPrivilege` checks the ledger against that baseline and writes the next ACL
  with it. A legacy ACL stays legacy; a current one stays current.
- `information_schema` grant views and reader-domain registration accept both
  forms, through `readRole`.

## Unchanged

The lock, ledger, verification read-back, binding checks, prefix rules and the
error texts. `rbacBaseACL` (the documented query command profile) is unchanged.

## Acceptance

- Unit: both policies contain the three commands; each baseline round-trips with
  0, 1 and 2 prefixes and is never parsed by the other; extra topology rules,
  `+@all` and another domain's baselines are refused; `readRole` returns the
  legacy baseline and its prefixes for a legacy ACL.
- Integration (`TestSQLRBACSelect`, Redis Software, 4x QPF verified): passes on
  the OSS Cluster API and on the proxy endpoint. Its new
  `legacy_baseline_keeps_its_form` subtest stores the legacy baseline through the
  management API, then GRANT and REVOKE keep that form.
