# Contract

Date: 2026-12-14. Status: implementation.
[Intent](intent.md) · [Plan](plan.md)

An independent ARROW.HASHAGGREGATE.DISTINCT capability and default-on
REDIS_ARROW_EXACT_COUNT_DISTINCT switch admit COUNT(DISTINCT direct_column).
Eligible columns are plain signed integers, dates or exact decimals up to
precision 34 and scale 18. The input type/scale is fixed by the binding.
Text, floats, expressions, multiple inputs, aggregate filters/order, aliases,
encoded fields and retained execution keep the prior path.

Native count_distinct reductions retain exact i128 sets. NULLs contribute no
member; duplicate physical rows and weighted matches contribute once. All
sets across groups and reductions share a 65,536-entry limit per reducer;
parallel merge unions and enforces the same combined limit. Ordinary aggregate
Partial layout stays 48 bytes, and ordinary reductions allocate no sets.

Each partial emits count_i as its cardinality and non-NULL Binary value_i as
strictly increasing signed i128 coefficients, each encoded as sixteen
little-endian two's-complement bytes. Empty input emits an empty state and zero.
The driver checks field types/names, byte/cardinality agreement, uniqueness,
order and numeric bounds, then unions coefficients per SQL group/reduction.
Never sum cardinalities. The driver enforces 65,536 new union members across
the entire operation, checks cancellation and retains allocation accounting.
A resource refusal discards partial state and follows existing read-only
fallback before producing results; malformed protocol data remains an error.

Counters exact_distinct_partials, exact_distinct_values_received and
exact_distinct_values_retained identify partial-set rows, received cardinalities
and newly retained union members. They do not directly measure source rows
avoided. Counters can include a native attempt whose later capacity refusal
causes whole-query fallback; positive counts alone do not prove that the final
query completed natively. No scalar cardinality approximation is used.
