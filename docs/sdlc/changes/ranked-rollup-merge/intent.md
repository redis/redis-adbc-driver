# Intent

Date: 2026-12-13. Requestor: alberttwong.
Source: [PR #1084](https://github.com/redis/redis-adbc-driver/pull/1084),
head `0c50f853`, merged with main `2d187cce`, then `ce49c7fa`.
Status: implemented; validation recorded in [plan](plan.md).

Restore mergeability while retaining the PR's exact shared SUM and ranked
membership behavior and main's native join cleanup and aggregate paths.
No benchmark rerun or protocol change is in scope.
See [spec](spec.md). No maintainer approval is inferred.
