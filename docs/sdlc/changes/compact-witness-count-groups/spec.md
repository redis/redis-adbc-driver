# Specification

The grouped outer witness query already proves one direct COUNT(*), one
ordinary text group, and exact signed correlation operands. Read validated
partial record batches into typed tuple positions, keeping counts and NULL
bits. Deduplicate label storage and retain first-seen group order.

When every projected witness succeeds, evaluate correlations against a
transient row containing the signed operands. Materialize only surviving final
groups. Preserve the ordinary expression evaluator and its fallback. The
fallback can construct ordinary rows from the already fetched typed counts.

Check the record schema, signed values, mixed NULL states, checked count
addition, total reply row budget and group capacity. Use
`REDIS_ARROW_COMPACT_WITNESS_COUNTS=0` to select the existing group merge.

[Intent](intent.md) · [Verification plan](plan.md)
