# Explicit key discovery contract

- Accept byte-exact key equality, null-safe equality, equality ANY, and OR
  expressions built from bounded branches. Byte-exact string casts of literal
  or bound values and typed arrays retain exact keys.
- An AND branch can use its leading key guard when the guard is false outside
  the candidate set. A nullable guard may still evaluate the right operand
  outside that set, so it does not justify pruning there.
- Keep the aggregate 128-term and 1 MiB request bounds, the 16,383-document
  explicit membership proof and the 4,095-document scan proof. The original
  SQL and the application index's filter and prefixes still determine results.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
