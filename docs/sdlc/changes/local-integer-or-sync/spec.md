# Local integer OR integration specification

Date: 2026-12-13. Requestor: Albert Wong. Status: implemented; validation in [plan](plan.md).
Sources: PR head `99a8e7cb` and main `9337cb70` (via `9b2f434a`).
PR: [#1077](https://github.com/redis/redis-adbc-driver/pull/1077).

Append V12 to the optional COMMAND INFO probe after the existing positive-plan, positive-executor and join-drop commands. Detect it only from its own reply (index 25), with truncated replies disabling missing capabilities. Preserve the existing probe positions. The concurrent PR-branch update `c18a3965` adds V13 mixed WHERE arms; append its probe after V12 and read only reply index 26. Test V12/V13/drop independently across truncated tails.

Keep contiguous and factored integer bounds before the V12 disjunction binder. Preserve both planner paths and all metrics. Enabling V12 capability must not change factored bounds or emit integer_any for those predicates.

Acceptance: name-based capability tests cover independent presence and truncated replies; existing OR and factored-demand binder tests pass. Unit-only validation does not establish live V12 module compatibility.

See [intent](intent.md) and [plan](plan.md).
