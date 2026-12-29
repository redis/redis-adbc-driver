# Subquery key admission

- Reuse exact text keys from cached positive IN subqueries, equality ANY
  subqueries, and proven single-key EXISTS correlations. The same
  512-term and 1 MiB request budgets cover the combined bound.
- Allow a speculative read past 128 rows for an in-memory relation or
  a pinned managed snapshot projecting one width-limited text column.
  For the larger snapshot read, the filter can read only that same
  column, and the width must bound the projected bytes to 1 MiB.
  Computed LIMIT or OFFSET expressions stay on the ordinary path.
- Use the existing application-index membership proof for all pending
  candidates. The 16,383-document proof bound and full SQL recheck also
  apply when the key set spans multiple requests.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
