# Specification

A managed direct scalar aggregate can bind ordinary text and exact decimal
predicates to its decoded input slots. Start-at-one numeric SUBSTRING and
SUBSTR with a literal length of 0–32 can check up to 12 literal equalities
using one Unicode prefix extraction. Preserve SQL three-valued logic and the
ordinary evaluator for fixed, collated, or aliased strings, mixed comparison
types that may fail, and unsupported expressions.

Positional HASH and IPC reads decode all required columns before the
bound predicate decides whether to invoke the aggregate accumulator.
An excluded row contributes to neither the accumulator nor matched-row
diagnostics. `REDIS_ARROW_TYPED_TEXT_RESIDUAL=0` selects the previous path.
`typed_aggregate_residuals` counts completed scans with the extended binder.

See [intent](intent.md) and [verification](plan.md).
