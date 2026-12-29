# Boolean key proof

- Extend bounded key proofs through double negation, Boolean equality
  and distinctness against literal TRUE or FALSE, and Boolean tests.
- For tests that accept NULL, require proof that NULL cannot occur
  outside the candidate keys. Preserve evaluation of earlier
  conjuncts and of later conjuncts following a NULL.
- Evaluate the original SQL predicate on fetched rows. Preserve
  application-index membership and the existing key request and
  16,383-document point-read proof limits.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
