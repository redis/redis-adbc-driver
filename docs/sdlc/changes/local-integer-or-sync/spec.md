# Local integer OR integration specification

Date: 2026-12-13. Requestor: Albert Wong. Status: implemented; validation in [plan](plan.md).
Sources: PR head `99a8e7cb` and main `9337cb70` (via `9b2f434a`).
PR: [#1077](https://github.com/redis/redis-adbc-driver/pull/1077).

Preserve main's optional COMMAND INFO positions through decimal cohort: positive plan/executor at 22/23, integer range at 24, drop at 25 and decimal cohort at 26. Keep DATE membership at index 27 and group keys at index 28; append V12 at index 29 and V13 mixed WHERE arms at index 30. Truncated replies disable each missing capability independently. Tests cover separate command presence and truncated tails.

Share the multiway binder across range, OR and mixed-arm entry points. Preserve each capability gate. Combined DATE/integer-range and OR/mixed payloads fall back before native dispatch because their versioned contracts are independent.

Keep contiguous and factored integer bounds before the V12 disjunction binder. Preserve both planner paths and all metrics. Enabling V12 capability must not change factored bounds or emit integer_any for those predicates.

Acceptance: name-based capability tests cover independent presence and truncated replies; existing OR and factored-demand binder tests pass. Unit-only validation does not establish live V12 module compatibility.

See [intent](intent.md) and [plan](plan.md).
