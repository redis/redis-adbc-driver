# Intent: restore singleton grouped-join PR mergeability

Date: 2026-12-13. Requestor: alberttwong. Status: implemented; human review pending.
Source: PR head `90c613ba30e7100126e028a31671eea744a89843`.

[PR #1020](https://github.com/redis/redis-adbc-driver/pull/1020) conflicts
with main in Arrow scan metrics and the analytical harness metric inventory.
Merge current main while retaining both singleton-cross and anti-join metrics.
No benchmark timing or new optimization behavior is in this repair's scope.

See [spec](spec.md) and [plan and evidence](plan.md).
