# Disjoint projected join branches

- After the ordinary derived projected join declines, admit one top-level OR of two conjunctions of exact text equalities.
- Require both conjunctions to constrain a shared grouping column to different literals. Each resulting group is produced by one branch at most, so return both sets of final aggregates with the ordinary outer projection and ordering.
- Run each branch under the original statement snapshot. Keep other predicates on both branches. For overlapping or unsupported predicates, use the existing executor.
- Set `REDIS_ARROW_DISJOINT_JOIN_BRANCHES=0` to use the previous strategy.

[Intent](intent.md) · [Verification plan](plan.md)
