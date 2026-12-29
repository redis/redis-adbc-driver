# Membership key proof

- Recover exact physical keys by removing fixed text from literal
  LIKE targets, array elements, and bounded subquery values, including
  key values in row membership.
- Preserve SQL NULL and empty-set behavior. A nonmatching affix
  excludes an equality ANY candidate and makes equality ALL false.
- Preserve SQL short-circuiting, application-index membership, the
  original comparison, and the complete 16,383-document proof limit.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
