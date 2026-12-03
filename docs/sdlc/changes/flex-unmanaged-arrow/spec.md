# Spec

2026-12-03; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

- **Index definition.** In Flex mode the membership index is
  `SCHEMA __adbc_membership TAG`: a TAG attribute on a field that no row has.
  Unmanaged creation rejects public column names beginning with `__`, so no
  column writes it. Default mode keeps `SCHEMA <first column> TAG NOINDEX`.
  Both are built with `SKIPINITIALSCAN` on the same prefix as before.
- **Membership.** Search counts every HASH under the prefix as a document,
  whether or not it has the field, so the existing `FT.SEARCH … INKEYS`
  membership check finds every row; no application value is indexed, and no
  field gains pushdown.
- **Replacement.** The preflight permission checks use the same `FT.CREATE`
  arguments. After creation, the new index must have exactly that one
  attribute, with `SEPARATOR ,` as its only option in Flex mode (`NOINDEX` and
  `SEPARATOR ,` in default mode), or the replacement fails with 40001 as
  before. The preflight's rule that every index attribute is a table column
  allows `__adbc_membership` (TAG, unaliased) in Flex mode, so a table built by
  Flex creation or replacement can be replaced again.
- Error handling, phases, consent, counts and the no-replay rules are
  unchanged.
