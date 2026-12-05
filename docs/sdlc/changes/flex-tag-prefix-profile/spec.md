# Spec

2026-12-05; see [intent](intent.md), [plan](plan.md) and [validation](validation.md).

## Contract

`prefixComplete` returns false at once when the store is in Flex mode (`store.flexEnabled()`), before it reads an overlay's segments or sends `FT.PROFILE`. `planWhere` then leaves the `LIKE` out of the index query and keeps it as a residual, which it already did after the refused profile: the plan and the results are the same as before, with one round trip fewer per prefix and statement. The driver builds no TAG suffix or infix query, so nothing else changes.

## Checks

- `TestFlexTagPrefixNotProfiled` (unit, no Redis): with a command-counting hook on an unreachable client, default mode sends one profile for two calls in a statement (the second is cached) and Flex mode sends none; neither counts the prefix as complete, and Flex mode doesn't count an overlay's prefix as complete either. It fails without the fix (`flex=true: 1 commands, want 0`).
- `TestSQLTagPrefixExpansion`: besides the plan and results it already checked, it counts `FT.PROFILE` per statement with `rowReads`, for a single prefix and for two prefixes on one column. Flex mode must send none, default mode at least one. A new result check covers the two-prefix query.

## Risks

If a future Search on Flex accepts TAG prefix queries, Flex mode keeps checking prefixes on the rows until this check is revisited. That costs reads, not correctness.
