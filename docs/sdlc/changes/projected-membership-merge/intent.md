# Intent: restore projected membership mergeability

Date: 2026-12-13. Requestor: repository user. Status: implemented; human review pending.
Source: PR head `8483a28e9384762785e8aa2bfbe0e4092b2ce1c0` and main `60aa150f0`.

[PR #1072](https://github.com/redis/redis-adbc-driver/pull/1072) conflicts with
main after positive-semijoin capability discovery was added. Preserve both
optimizations and their independent capability negotiation while resolving the
merge. SQL execution and historical benchmark claims remain outside this fix.

See [spec](spec.md) and [plan and evidence](plan.md).

Follow-up on 2026-12-13: main `9b2f434a64c95aaf6dfc52b5744da1c811e7fa93`
adds advertised join-plan cleanup at the previous GROUPKEYS reply position.
Preserve the cleanup command and append GROUPKEYS after it, keeping independent
capability detection and both parents' regression tests.
