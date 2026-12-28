# Exact managed row IDs

Use the same Redis integer counter and snapshot writer fences on RAM and Flex.
Parallel appends use the same signed 64-bit limit and existing compare-and-swap
admission. An overflowing insert fails without advancing the counter.

Use exact ordered directory members and stored decimal IDs for row identity.
Search's numeric visibility masks remain limited to exactly representable IDs.
Flex's optional window-count heuristic declines large sparse ranges and IDs
at or above 2^53. Directory reads can still return exact rows in those ranges.

See the [intent](intent.md) and [plan](plan.md).
