# Grouped membership capability integration

Date: 2026-12-15. Requestor: alberttwong. Status: implemented; human review pending.
Source: [PR #1159](https://github.com/redis/redis-adbc-driver/pull/1159),
head `5d05778b`, merging main `d639d9fc`.

Restore mergeability while preserving main's typed HASH export and exact DISTINCT
capabilities alongside the PR's V18 grouped membership optimization. This repair
adds no benchmark claim or SQL execution behavior.

See [spec](spec.md) and [plan and evidence](plan.md).

## Automatic fastest-profile activation

The requestor also requires V18 to activate automatically in `fastest`, without
separate opt-ins. Both existing gates already call `arrowProfileOptimization`,
which enables them in fastest statement contexts when no override is present.
Preserve that behavior and make its regression coverage and documentation
explicit. See the updated [spec](spec.md) and [plan](plan.md).
