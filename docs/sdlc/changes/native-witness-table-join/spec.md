# Specification

Discover the optional `ARROW.SEGMENT.TABLEJOIN.PLAN.V7` command and use it
only for a proved inner multiway join with two projected witnesses over its
fact generation. Require one unfiltered EXISTS and one NOT EXISTS with a
strict comparison of projected columns. Both witnesses must compare a
signed fact key and use the same signed `<>` operand on each side.

Name the complete pinned projection in the prepare request. The order
column must already bind a direct inner dimension. The returned groups use
the original group columns and exact COUNT(*) multiplicity. Check the
complete source page and row receipt, bounded retained state, and the
number of fact rows discarded before grouping. Keep the existing native
table join and driver witness path for unproved programs or refused plans.
Use `REDIS_ARROW_NATIVE_WITNESS_JOIN=0` for the existing execution path.

[Intent](intent.md) · [Verification plan](plan.md)
