# Positional SELECT and full join execution

An eligible row-local SELECT reads an immutable positional memory relation
through one scratch row. Its full WHERE pass precedes window evaluation,
ORDER BY, and LIMIT. Ordered small limits retain the existing bounded top-K. A two-input FULL join with a bounded result and one or two
plain signed integer or date equalities can hold output rows as pairs of input
positions. Right chains retain duplicate order. The output preserves the
ordinary left-major order and appends unmatched right rows in their input order.
NULL keys stay unmatched. Unsupported plans keep the existing execution.

Each path has an independent gate and a statement counter. Retained execution
and scan sources with additional lifecycle semantics use the established
reader.

[Intent](intent.md) · [Verification plan](plan.md)
