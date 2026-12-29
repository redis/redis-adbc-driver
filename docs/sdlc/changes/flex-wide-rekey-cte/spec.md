# Managed rekey and CTE behavior

- Enable wide singleton staging at the managed table rewrite shared by ALTER
  TABLE, CREATE INDEX and physical rekeys. A successful rekey uses new row
  keys and a new Search index while earlier readers retain their generation.
- Enable the same path when a managed data-modifying CTE dispatches a write
  directly. The outer statement and its CTEs publish together. A later SQL
  error aborts the workspace.
- Row images within the existing 64 MiB packet bound can use an expiring
  scratch HASH and the fenced row-batch function. Arrow and import utility
  row writes keep the 24 MiB function-argument budget.
- Select physical rekeying in the paired fixture with the existing
  `adbc.redis.rename_rekey=true` option on both backends.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
