# Specification

Dated 2026-12-07 America/Los_Angeles (2026-12-08 UTC). Status: implemented and primary validation
complete; supplemental memory validation and cleanup passed. Human review is outstanding.
See [intent](intent.md) and [plan](plan.md). Frozen baseline is
`70dd374c9174e76de3f356d6908db49645a7ea27`, the frozen main baseline after #882 and #883.

Typed partial combiners may reuse storage proportional to the number of group
expressions. Scratch belongs to one combiner/worker, never a shared plan or global
pool. Encode the key through the unchanged `rowKey`, then clear scratch references
before flush, further evaluation or error propagation. Group representatives,
stored keys, decimals and emitted tuples must retain their existing ownership.

Keep generic `groupValues` consumers owning their returned storage: tuple
construction can mutate group keys through the grouping-set mask and append
other values. Preserve expression evaluation order, error/SQLSTATE behavior,
NULL/NaN/signed-zero/exact decimal grouping, zero-column grouping, admission,
spill/high-cardinality fallback, snapshot visibility and cancellation. Do not
change HASH commands, raw RESP buffering, SQL or dependencies in this experiment.

Compare baseline and changed source revisions on identical loaded SF 0.1 fixtures
and resources on the same three EC2 hosts. All four engines must fully fetch and
independently validate one warm-up plus three timed executions of every query.
Require live RAM/4x QPF pre/post proofs, TLS/RESP3, source/SQL/harness/library pins,
and unchanged numeric tolerance. Keep native timings separate from instrumented
Go allocation/CPU/GC profiles. Allocation traffic is not peak memory or a
guaranteed latency improvement. Keep deployment identifiers, policy references,
credentials, Software licenses and raw operational artifacts private.

See [validation](validation.md) and [PR #890](https://github.com/redis/redis-adbc-driver/pull/890).
