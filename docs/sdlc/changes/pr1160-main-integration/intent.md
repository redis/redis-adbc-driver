# PR 1160 main integration

Date: 2026-12-15. Requestor: repository user ("fix PR 1160").
Source: PR head `3393ac1d`, main `947d110c`. Status: implemented; local checks passed, fresh CI required.
[Specification](spec.md) · [Plan and evidence](plan.md) · [PR](https://github.com/redis/redis-adbc-driver/pull/1160)

Resolve the merge conflicts preventing the native composite-count intermediate
from integrating with main. Preserve main's typed HASH and exact DISTINCT
capabilities and the PR's existing SQL behavior. Benchmark reruns and new
performance claims are outside this integration fix.
