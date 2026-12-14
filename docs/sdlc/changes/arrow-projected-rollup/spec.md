# Projected rollup contract

The projected path admits exact integer and decimal sums over eligible joined fields. It preserves all subtotal masks, empty totals, and the behavior of `SUM` and `SUM(COALESCE(value, 0))`. When a projection or argument cannot prove the same semantics, use the existing rollup plan.

See the [intent](intent.md) and [verification plan](plan.md).
