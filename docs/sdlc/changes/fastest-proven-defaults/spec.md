# Automatic selection contract

The 15 evidence-backed switches listed in the [audit](audit.md) use the existing
`arrowProfileOptimization` policy. With no environment override they are enabled
in an eligible fastest statement context and disabled in standard. Explicit `0`
continues to disable a path; explicit `1` retains diagnostic selection in standard.
No process-wide environment mutation or global profile state is introduced.

Thread the existing statement context through native Decimal grouping/top-K,
window average eligibility, positional ratio binding, mixed-prefix capability
selection, failed-plan cleanup and join pushdown planning. Helpers that already
have an execution environment use its context. Recomputed private join plans
retain the same context, including deferred and scalar consumers.

Keep every existing capability, schema, snapshot, ACL, input-bound, overflow,
NULL/order, uncertain-outcome and fallback check. The broader profile still
requires a supported direct Arrow backend, capable RAM endpoint, unrestricted
reader and applicable compute settings. Neither standard nor another connection
inherits a fastest connection's selection. The pre-existing automatic defaults,
including typed HASH exports, exact DISTINCT, native source insert transactions,
wide reads, typed writes and derived top-K, retain their behavior.

The remaining explicit optimization switches have documented exclusions. V17
native equality has no performance claim in its merged PR; shard cursors and
filter plan handles were slower than paging/inline plans; snowflake date sideways
regressed the canonical Q72 run. Timing/telemetry controls and explicit physical
projection/index-field configuration are not performance opt-ins.

Acceptance: source gate inventory, automatic/standard/override and unsupported
helper tests, exact SQL result/metric differentials for automatic execution,
full unit-only suite, vet, formatting and focused verified Software checks.
Report external Arrow-module skips and do not claim a new benchmark result.
See [intent](intent.md) and [plan](plan.md).
