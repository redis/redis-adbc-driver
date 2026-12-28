# SQL contracts

- Temporary table statistics count visible rows, including changes across
  segments and excluding deleted versions.
- A direct TYPE command permission refusal can leave an INKEYS miss unresolved
  until the driver obtains a complete key list from the same application
  index. The existing proof budget, source filters, and HASH read permissions
  still apply. Unknown outcomes and key-specific permission failures remain
  errors.
- When a driver-owned managed Flex TAG would split a UTF-8 character at the
  native limit, retain the full value and publish the segment without that
  TAG attribute. The managed descriptor stops using the attribute for SQL
  predicates across all segments. The fallback fact survives append rebases
  and index rebuilds. SQL evaluates the original HASH value. Application-owned
  and live indexes retain their server behavior.

See the [intent](intent.md) and [plan](plan.md).
