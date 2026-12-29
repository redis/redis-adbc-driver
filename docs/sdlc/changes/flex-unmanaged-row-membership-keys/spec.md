# Tuple membership proof

- Positive uncorrelated row-valued IN and equality ANY can use a
  byte-exact `__key` at any tuple position. Other left operands must be
  local columns or literals so key discovery cannot skip their evaluation
  effects. A NULL in the key position keeps ordinary planning.
- Reuse materialized subquery rows or the existing bounded speculative
  read contract. For managed tuple projections, width-limited text and
  integer columns must fit the combined projected-byte budget, and
  filters must read only projected columns.
- The application index still governs membership within the existing
  16,383-document proof bound. Keep the original tuple comparison,
  including NULLs in non-key fields and mismatched non-key values.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
