# Reduce materialization of grouped prefix SUM inputs

The December 13 matched Q51 run still spent most of its time before the
outer ordered window after module reduction. The existing merger allocates
general SQL group maps and exact accumulators for both grouped arms.
Direct integer and date grouping keys and a single decimal sum admit a
smaller execution path.

[Specification](spec.md) · [Verification plan](plan.md)
