# Conditional key proof

- A searched CASE can use the union of bounded WHEN conditions when its
  default is false or NULL. A simple CASE uses exact equality against
  the physical key in each WHEN.
- A COALESCE of key-bounded Boolean predicates and false or NULL literal
  arguments can use the union of their keys. Outside those keys it is
  false or NULL. A leading AND can skip its right operand only when
  the left operand is guaranteed false there.
- Evaluate the original expression on candidates, including first-match
  CASE ordering, lazy COALESCE evaluation, and application-index FILTER
  membership. Keep the existing request budget and 16,383-document
  point-read proof limit.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
