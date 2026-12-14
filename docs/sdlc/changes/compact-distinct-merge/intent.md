# Repair compact DISTINCT integration

Date: 2026-12-13. Requestor: repository user. Status: merge repair implemented.
Source PR head: `c78205fa`; main integrated through `3d79c4b9` (after `7714c197`, `e09a419a` and `9b2f434a`).

[PR #1065](https://github.com/redis/redis-adbc-driver/pull/1065) conflicts
with the compact item HAVING consumer in the shared native join dispatcher.
Preserve both consumers and restore mergeability without changing their gates,
wire protocols, SQL behavior or historical benchmark claims.

[Specification](spec.md) · [Plan and evidence](plan.md)
