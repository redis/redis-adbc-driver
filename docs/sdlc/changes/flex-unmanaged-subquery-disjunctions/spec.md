# Bounded subquery key discovery

- Use the complete decorrelated EXISTS key set for a single byte-exact
  equality to the outer physical `__key`. Preserve application index
  membership and evaluate the original predicate on every candidate.
- For positive uncorrelated key IN under OR, reuse cached result rows or read
  a small, plain key projection with a pure predicate. Bound early reads to
  128 input rows in total from materialized relations or verified pinned
  snapshots. A speculative read error falls back to ordinary SQL evaluation.
- Preserve nullable guards and evaluation order for volatile or complex
  subqueries. Retain the aggregate 128-term and 1 MiB request bounds, the
  16,383-document explicit proof and the 4,095-document scan proof.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
