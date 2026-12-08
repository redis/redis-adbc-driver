# Intent for exact decimal scratch (#899)

Date: 2026-12-08 America/Los_Angeles. Requestor: Albert Wong. Baseline: `88e23655`. Status: implementation and local/EC2 validation complete; human review pending.

Implement [#899](https://github.com/redis/redis-adbc-driver/issues/899): reuse exact decimal expression scratch in the existing per-worker aggregate DAG. Preserve #898 decoding and all transport/group/spill strategy. Leave #679 join layouts to the other session. Compare fresh same-host SF 0.1 passes and separately the previous #898 run.

See [spec](spec.md), [plan](plan.md).

See [validation](validation.md) for actual evidence.
