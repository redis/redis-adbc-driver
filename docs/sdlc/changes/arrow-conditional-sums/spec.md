# Conditional segment SUM contract

The direct client discovers `ARROW.SEGMENT.TABLEJOIN.PLAN.V6` through COMMAND
INFO, in addition to the existing V5 capability. With both present, the
existing join-expression optimization enabled, and
`REDIS_ARROW_SEGMENT_JOIN_CONDITIONAL_SUMS` unset or set to `1`, eligible two-table
INNER aggregate joins may carry a guarded SUM. Disabling the flag or using
an older module retains the existing driver evaluation.

Eligible SQL has the original shape
`SUM(CASE WHEN text_column LIKE 'literal-prefix%' THEN numeric_expression ELSE 0 END)`.
Only a searched CASE with one WHEN, an explicit integer zero ELSE, and an
existing supported fixed-point THEN expression is admitted. The prefix is
ASCII, at most 127 bytes, with no other `%`, `_`, or backslash. An empty prefix
is valid. The text column must have ordinary variable-length, uncollated
string semantics and be present in the immutable managed projection. The
existing key, projection, field, page, row, snapshot and numeric budgets apply.
CASE type resolution must retain the THEN expression's numeric kind and
scale; wider decimal precision is retained without changing input arithmetic.
Narrow integer branches widened by ELSE zero retain fallback.
Nested CASEs, nonprefix/escaped LIKE, NOT LIKE, AVG/MIN/MAX of this shape,
missing projections and other ELSE branches retain fallback.

The wire representation adds a nullable `when` field to the SUM reduction,
referencing a synthetic scale-zero numeric field with
`text_case: {op: "like_prefix", values: ["literal-prefix"]}`. Its existing
numeric `input` remains the THEN expression. The V6 module evaluates input
only for a true guard; false and UNKNOWN contribute zero. A true guard with
NULL input contributes NULL. No matching rows still yield SQL SUM NULL.
The unconditional denominator is a separate ordinary reduction. Module
fixed-point budget refusals still discard all partials and use the existing
exact driver fallback; they must not hide SQL errors from selected branches.

This adds no automatic projection publisher. Required columns such as
`part.p_type` must already be explicitly projected. V5 conditional indicators,
SQL text, storage ownership, ACL checks, snapshot lifetime, transport error
handling and aggregate merge/result typing retain their existing contracts.

See [intent](intent.md), [plan](plan.md) and [validation](validation.md).
