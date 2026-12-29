# Concatenated key proof

- In equality and null-safe equality, invert text concatenations around
  one physical key when the surrounding text is fixed, byte-exact,
  and non-NULL. Unbounded text casts preserve those bytes.
- A mismatching prefix or suffix makes a non-NULL comparison false.
  Preserve SQL NULL behavior and the evaluation order of other
  expressions. Keep dynamic text and truncating casts on ordinary
  evaluation.
- Verify application-index membership and recheck the original SQL.
  Keep the 16,383-document complete point-read proof limit.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
