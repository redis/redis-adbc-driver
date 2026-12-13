# Projected witness pruning intent

Date 2026-12-12. Source `85046ba0`. Requestor Albert Wong. Author Codex.
Status candidate for review. [Parent change](https://github.com/redis/redis-adbc-driver/pull/972).

Correlated EXISTS and NOT EXISTS can send the same outer keys to every batch
of projected pages. Sparse probes should avoid pages that cannot match and
send each remaining batch only the keys it can match. The existing module
protocol and SQL results should carry through unchanged.

See [specification](spec.md) and [verification plan](plan.md).
