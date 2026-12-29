# Subquery key proof

- Use the positive membership proof for negated NOT IN, including
  Boolean tests that require NOT IN to be false. For scalar equality
  ALL and negated inequality ANY, use the existing all-elements
  equality proof.
- Reuse the original subquery cache. Apply the existing speculative
  read budget and eligibility checks. Keep correlated subqueries and
  unread volatile subqueries on the ordinary evaluation path.
- Evaluate the original predicate and preserve NULL, empty results,
  surrounding expression order, and application-index membership.
  Keep the 16,383-document point-read proof limit.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
