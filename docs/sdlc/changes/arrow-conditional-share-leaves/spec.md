# Projected conditional share contract

- One small leaf must contribute exactly one integer key after an exact filter. An unfiltered label leaf must have unique non-NULL integer keys filling a contiguous range. Both leaves must join once and otherwise have no influence on the result except the label's use in the CASE.
- Read those leaves under the statement pin. Substitute an equality and a bounded integer range. A missing, duplicate, discontinuous or unsupported proof uses the ordinary executor.
- Group the retained projected join by year and the label's integer key. Combine exact decimal subtotals by year in the driver, preserving NULL and ELSE-zero semantics. Keep the original outer SELECT and ordering.
- Set `REDIS_ARROW_DERIVED_CONDITIONAL_SHARE=0` for the prior path.

[Intent](intent.md) · [Verification plan](plan.md)
