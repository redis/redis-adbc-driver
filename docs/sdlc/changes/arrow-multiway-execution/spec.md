# Arrow OLAP join execution contract

- Admit up to four bounded build relations for a projected shard-local
  equijoin. Cost connected inner join orders. Keep SQL order across
  supported composite LEFT lookups and preserve NULL extension.
- Use exact build membership to reject probe rows before decoding
  measures. Prune pages with verified probe-key bounds and sparse keys.
- Reuse projected fixed-point sums in eligible grouped membership
  queries. Preaggregate eligible COUNT joins while preserving duplicates,
  NULL counted values, and unmatched groups.
- Preserve positional columns through the serial join probe and use one
  transient row for final SQL expression evaluation.
- Keep snapshot routing, visibility, and ACL proofs. Decline unsupported
  shapes or exhausted module budgets through the existing SQL paths.

See the [intent](intent.md) and [implementation and verification](plan.md).
