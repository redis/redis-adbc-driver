# Joined scalar probe contract

- Extend scalar probing to ordinary inner joins of stored tables. The existing aggregate, volatility, equality-type, indexing, and outer-reference checks still apply.
- Group by the original inner correlation columns. Each probe batch adds an exact predicate for its keys and plans the join's input filters on a private copy.
- Preserve the existing cache and empty-input aggregate semantics. A NULL outer key matches no inner rows. A failed or inexact probe leaves unanswered keys to the original per-key evaluation.
- Set `REDIS_JOINED_SCALAR_PROBE=0` to use the previous strategy for joined subqueries.

[Intent](intent.md) · [Verification plan](plan.md)
