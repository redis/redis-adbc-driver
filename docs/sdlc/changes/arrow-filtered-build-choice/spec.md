# Filtered build selection contract

The existing raw-size choice remains the initial orientation. With
`REDIS_ARROW_SEGMENT_TABLE_JOIN_PRUNING` enabled, bind both eligible INNER
orientations and choose the alternative only when its retained page row count
is strictly smaller. Reuse exact generation-bound page summaries and the same
pruning logic used to submit build pages. Keep all predicates in the module
plan; this comparison changes execution cost, not SQL filtering.

Preserve LEFT direction, raw row/page admission limits, binding refusals,
pruning-disabled behavior and ties. Use no new command, capability or public
setting. Multiway join ordering remains separate. This is a conservative page
cost comparison, not a new cross-table selectivity estimate or a claim that
all TPC queries become faster.

See [intent](intent.md) and [validation](plan.md).
