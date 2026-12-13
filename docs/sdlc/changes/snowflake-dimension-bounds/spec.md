# Carry pinned key bounds across inner equality joins

A streamed snowflake can constrain an indexed child integer key to the
min/max interval of the equal parent key. Both inputs must have complete,
compatible projection descriptors for the pinned generation. Require at
least a quarter of the child's projected rows outside the range. Keep all
join comparisons and residual filters. Preserve prior access when a bound
is missing, unrepresentable by Search, or crosses an outer join. Decline
when any pushed input predicate can fail, so a narrowed scan cannot change
error evaluation order. Derived bounds do not count as independent
constraints for other sideways filtering.

[Intent](intent.md) · [Verification plan](plan.md)
