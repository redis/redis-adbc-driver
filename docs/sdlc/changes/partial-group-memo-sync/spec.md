# Contract

The shared aggregate-state merger owns the per-execution partial-group memo.
Both ordinary finalization and projected AVG rollup capture use that merger and
its context for memo-hit metrics. Exact sums and partial counts remain intact
until finalization; the memo never stores finalized averages. Retain existing
partial-reply validation, budget fallbacks, tuple ownership and default-off
multiway-join admission.

See the [intent](intent.md) and [verification plan](plan.md).
