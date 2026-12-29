# Scalar subquery range proof

- Resolve supported scalar and row-comparison subquery endpoints
  through the existing read budget and original statement cache.
- Identify a singleton when the leading opposing bounds share one
  byte-exact non-NULL key. For row ordering, the original predicate
  still compares the remaining fields at the boundary.
- Preserve evaluation order, cardinality errors, short-circuiting,
  application-index membership, and the 16,383-document point-read
  proof limit.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
