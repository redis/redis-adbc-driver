# Intent

2026-12-03; base `main` (`ed78ae0e`). Fixes #784. See [spec](spec.md),
[plan](plan.md), [validation](validation.md).

## Problem

In Flex mode, unmanaged Arrow `create` / `create_append` of a new table and
dedicated unmanaged replacement build a membership index whose one attribute
is the first column as `TAG NOINDEX`. Search on Flex refuses it (`Disk index
does not support NOINDEX fields`), after other steps have run:
- creation fails after its checks, and reports that it may have left an index
  or registration;
- replacement has already deleted every source HASH and dropped the index, so
  the prefix is left empty with no index, and none of the input is written.

The Go suite on Flex has 15 failures from this.

## Desired behavior

Both paths work on Flex v2 with Search, with a membership-only index that
Search on Flex accepts, and default mode is unchanged.

## Exclusions

- Registration of existing application indexes (adoption, foreign discovery)
  is unchanged.
- Unmanaged rows holding a field of 8 MiB or more aren't returned by Search on
  Flex's per-key membership query; that affects every unmanaged Flex read, is
  tracked separately, and isn't changed here.
