# Singleton range proof

- Require two leading, opposing inclusive bounds on the same physical
  key, with equal non-NULL byte-exact endpoints. Account for reversed
  operands and the SQL forms BETWEEN and BETWEEN SYMMETRIC.
- Keep the full SQL predicate for fetched rows. A singleton range may
  restrict an OR arm or act as the leading guard for remaining
  conjuncts. Earlier or intervening expressions keep their ordinary
  evaluation.
- Keep the existing key request bounds and the 16,383-document
  application-index proof limit. Open ranges, distinct endpoints, and
  padding-sensitive bounds use the ordinary planner.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
