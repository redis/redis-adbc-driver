# Scalar subquery key proof

- Accept a byte-exact key from an eligible uncorrelated scalar
  subquery or the selected column of a row-comparison subquery.
- Reuse the original cache and bound uncached reads with the existing
  subquery budget. Allow read-only equality filters on local columns
  within that budget. Resolve an empty result as NULL. Leave multiple
  rows and cardinality errors to the ordinary evaluator.
- Preserve short-circuiting, application-index membership, and the
  16,383-document complete point-read proof limit.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
