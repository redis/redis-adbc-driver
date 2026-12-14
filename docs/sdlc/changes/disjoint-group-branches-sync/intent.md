# PR 1060 integration intent

Date: 2026-12-13. Requestor: repository user. Status: implemented; no human approval inferred.
Source: PR head `f615d35e94a22187f0ae488372677cfb40cd08d4` and main `d3bac6d3d60b11cda3ff26a56b6d3c5a37728b66`.

[PR 1060](https://github.com/redis/redis-adbc-driver/pull/1060) cannot merge after
main added the grouped SUM pivot optimization at the same aggregate dispatch and
metrics locations. Restore mergeability while retaining both implementations.
This integration does not change either optimization's SQL eligibility or rerun
historical benchmarks. See [spec](spec.md) and [plan](plan.md).
