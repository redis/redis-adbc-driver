# Literal row key proof

- Recognize a leading scalar byte-exact key equality or null-safe
  equality in the comparison of literal row components. Use the
  same proof for positive literal row IN lists and bounded OR arms.
- Preserve the full row predicate and its evaluation order. Keep earlier
  expressions, nullable key guards, padding-sensitive comparisons, and
  row ordering comparisons on their existing paths when they cannot
  prove a bounded key.
- Keep the application index FILTER, the 512-term and 1 MiB request
  bounds, and the 16,383-document point-read proof limit.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
