# Specification

Date: 2026-12-13. Source: `95a677df1360486f5b05c01ce6e820c16b7776c5`.
Status: implemented. See [intent](intent.md) and [plan](plan.md).

For a marked relation-local disjunction, try the existing bounded disjunction
candidate builder before the broader equality-union builder. Retain the full
local predicate as a residual. The original joined-row residual also remains.

If any required term cannot use its index, retain the existing union and
residual fallback. Ordinary unmarked OR predicates keep their existing order.
Reuse existing term bounds and index safety checks.

Acceptance: the Q19 unit fixture includes both container unions and both size
ranges. Removing the size index yields the safe brand union and full residual.
The Q19 SQL fixture returns exactly `430.0000` with the optimization off and on.
