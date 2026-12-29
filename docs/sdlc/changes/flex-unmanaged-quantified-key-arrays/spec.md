# Quantified array key proof

- An exact non-NULL element of an equality ALL array identifies the
  only possible key. The ordinary SQL comparison still checks the rest
  of the array, including contradictory and NULL elements.
- Negated inequality uses the corresponding equality quantifier for
  proof. IS FALSE also maps an unknown comparison to false. An empty
  array whose quantifier is true for every key requires ordinary planning.
- Preserve evaluation order for earlier conjuncts and for a following
  conjunct when a proof can leave NULL. Retain application-index FILTER
  membership and the existing request and 16,383-document proof limits.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
