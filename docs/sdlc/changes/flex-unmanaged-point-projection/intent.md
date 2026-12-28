# Flex unmanaged SQL point-read projection

2026-12-28 · Baseline `368a0b950` · Requested by Albert Wong

RAM can fetch the selected HASH fields for a known application key. Flex
fetches the whole HASH after checking Search membership, including unselected
application payloads. Extend the projected read to Flex for SQL `SELECT`,
`UPDATE` and `DELETE` on directly adopted unmanaged tables.

See the [specification](spec.md) and [plan](plan.md).
