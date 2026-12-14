# Intent

Preserve the opt-in three-integer-key materialized join optimization in
[PR #1125](https://github.com/redis/redis-adbc-driver/pull/1125) while resolving
its conflict with current main. Preserve all metrics added independently on main.

Date: 2026-12-14. Requested by Albert Wong through the PR fix request.
Source: PR head `8114d55b`; merged main `933183e1`. Status: conflict resolved; local verification passed, CI pending.

[Specification](spec.md) · [Verification plan](plan.md)
