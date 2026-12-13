# Specification

A materialized full join with at least 1,024 rows on each side and one
or two simple column equalities can use fixed-width keys for integer
pairs or Date32-compatible DATE pairs. Confirm types before use and
fall back for unproven values, expressions, or retained allocation
budgets. NULL keys remain unmatchable. Right duplicates remain in
input order and the existing residual and unmatched-row paths apply.

The index uses one fixed-width key per distinct right key and a packed
link array with one entry per right row. `REDIS_FIXED_WIDTH_FULL_JOIN=0`
uses the previous index. `fixed_width_full_join_rows` counts input rows
for completed eligible joins.

[Intent](intent.md) · [Verification plan](plan.md)
