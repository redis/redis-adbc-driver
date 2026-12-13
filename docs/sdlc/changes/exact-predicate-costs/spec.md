# Contract

Date: 2026-12-13. Baseline: driver `63ae0d12`. Status: validated.
[Intent](intent.md) · [Plan](plan.md)

1. `REDIS_ARROW_RANGE_COST_STATS`: combine same-field literal integer/date
   comparisons into one interval (including open bounds, equalities, NULL and
   contradictions), then sum a complete bounded immutable distribution.
2. `REDIS_ARROW_OR_COST_STATS`: use complete marginals and a complete sparse
   pair table for a two-column positive equality OR, subtracting the exact
   overlap. NULL source values retain WHERE truth behavior in the estimate.
3. `REDIS_ARROW_SET_PAIR_COST_STATS`: replace independent scalar/IN or IN/IN
   marginals with the complete joint frequency after literal deduplication and
   intersection of repeated same-field constraints.

All follow the existing optimization convention (enabled unless explicitly
set to `0`). `REDIS_ARROW_PLAN_COST` remains the master switch; the existing
pair-stat switch also gates the two new multivariate estimates. The set-pair
extension additionally respects `REDIS_ARROW_SET_COST_STATS=0`. Unhandled
expressions and old/missing/truncated/invalid statistics retain prior costing.

Completeness means at most sixteen unique marginal values, exact non-NULL
frequency sum, a non-truncated pair distinct count, valid unique pair indexes,
and consistent row/marginal/NULL bounds. Arithmetic does not overflow while
validating or summing. Canonical integer encodings are required for ranges.

Factors reserve every field they consume; overlapping unsupported predicates
prevent admission. Page-pruned leading fields are not costed twice. New factors
cannot be reused by legacy scalar pairs. Exact per-field/pair counts are still
advisory: combining separate factors can assume independence, and no estimate
can discard rows or relax physical build/probe/work bounds.

Scalar-equality-only and no-statistics paths return before map allocation or
new environment checks. Optional typed module memo/slot-read counters tolerate
old absence and malformed values and never decide query behavior.

Cached text-dictionary receipts count both scalar text filters and V7 OR-group
leaves. Build receipt bounds sum the actual pages for each leaf's relation;
probe bounds count only fact leaves in the current page batch. Positive receipt
counts must stay within these bounds, and repeated build counts must agree.
