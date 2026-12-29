# Exact key proof

- Accept unbounded byte-preserving text casts on `__key`, case-sensitive
  LIKE patterns that decode to one byte string, `IS TRUE` around an already
  bounded predicate, and negated inequality or distinctness that proves
  equality.
- A fixed-width or truncating key cast, a wildcard or case-folded LIKE
  pattern, and a LIKE pattern that can match different UTF-8 byte sequences
  require ordinary evaluation. Keep NULL behavior when a predicate guards
  a later expression.
- Keep the existing 128-term and 1 MiB request bounds and the 16,383-document
  point-read proof limit. The application index proves source membership,
  and the executor evaluates the complete SQL predicate on fetched rows.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
