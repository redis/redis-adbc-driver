# Intent

2026-12-03; base `claude/flex-harness-gaps` (`3ab5042d`, #788). See
[spec](spec.md), [plan](plan.md), [validation](validation.md).

## Problem

The documentation and code call Flex mode an "experimental stopgap". The
driver now detects Redis Flex v2 with Search on disk when it connects, and
Flex v2 with Search is the Flex deployment the driver supports. The old name
implies a temporary workaround.

## Desired behavior

- Current documentation, instructions, code comments, error text, test names
  and benchmark options name the mode "Flex mode" and describe Redis Flex v2
  with Search as supported, with its documented SQL restrictions.
- Links keep working after the guide moves.

## Exclusions

- Behavior is unchanged, apart from the refusal text dropping "experimental".
- Dated records (change records, benchmark reports, performance reports and
  recorded check lists) keep their original wording; only links that pointed
  at the renamed guide change.
- No new support claim: Cloud SQL, older Flex builds, multi-shard Flex and the
  operations Flex mode refuses stay as documented.
