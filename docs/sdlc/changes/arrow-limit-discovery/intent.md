# Intent: dynamic Arrow source batching

2026-12-16 · Requestor: Albert Wong · Implementation draft.
Base driver: `152010d64`; companion module: apachearrow-module PR #112,
`e1377906145025b49fb48069300d7ad4c398b630`.

The user requested that the Redis ADBC driver consume `ARROW.LIMITS`, add
integration tests and open a draft PR. The previous insert-limit decoder assumes
an older four-element reply and rejects the new module's larger byte/value
budgets. Discovery occurs only once per conversion slice.

Use the owning shard's current JSON limits for packed/typed source HASH batches,
refresh before each request and preserve caller row preferences. Discovery errors
must stop rather than select an older-module fallback. Preserve source ownership,
registration guards, exact values, acknowledgments and no-replay behavior.

This change does not retune defaults, run a performance benchmark, change managed
publication, or dynamically resize read/Search/segment operators. See the
[specification](spec.md) and [implementation plan](plan.md).
