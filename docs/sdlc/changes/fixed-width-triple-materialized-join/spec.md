# Specification

The existing opt-in `REDIS_FIXED_WIDTH_TRIPLE_MATERIALIZED_JOIN=1` path applies
to INNER/LEFT materialized joins with three direct integer column equalities,
at least 1,024 rows on each side and at most 131,072 combined input rows.
The parent materialized-join optimization must also be enabled. Aliased types,
unproven native values and retained allocation budgets use the existing path.
NULL keys do not match; duplicate order, residual filters and LEFT extension
remain unchanged.

The metrics JSON must include `fixed_width_triple_materialized_join_plans`
alongside main's segment-prefix, positional-join, decimal-ratio and decimal-topk
metrics. The conflict resolution changes no join eligibility or execution code.
Historical benchmark claims in the PR are not new validation of this merge.

[Intent](intent.md) · [Verification plan](plan.md)
