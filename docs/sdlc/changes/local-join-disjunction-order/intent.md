# Intent

Date: 2026-12-13. Source: `95a677df1360486f5b05c01ce6e820c16b7776c5`.
Status: implemented; validation recorded in [plan](plan.md).
Requestor: repository user requesting a fix for [PR #1043](https://github.com/redis/redis-adbc-driver/pull/1043).

CI's `TestLocalJoinQ19PartDisjunction` fails because a broad brand equality
union wins before the bounded local disjunction can preserve its container
and size restrictions. Restore the intended candidate filtering without
changing SQL residual checks or enabling additional query optimizations.
See the [specification](spec.md) and [original change](../local-join-disjunction/intent.md).

No new benchmark or performance claim is part of this fix. Human review remains pending.
