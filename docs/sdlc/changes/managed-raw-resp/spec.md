# Specification

Dated 2026-12-07; validated 2026-12-08 UTC. Status: implemented and verified;
human maintainer review outstanding. See [intent](intent.md), [plan](plan.md)
and [validation](validation.md). Final measured production source is
`2942f9d2ac614a45517fcff6c04d299628d7cf24` in
[PR #882](https://github.com/redis/redis-adbc-driver/pull/882). Baseline: resolved PR #879 merge commit
`7a076de4420de359162c645771e6be5b275feed6`.

Select raw transport before execution for aggregate requests with an immutable
managed descriptor and identity list aliases. Existing Flex, unmanaged, live and
nonidentity alias paths retain their selection rules. No consumed command may be
replayed through the generic decoder. Preserve same-node cursor reads, recovered
cursor cleanup, bounded cancellation cleanup and fail-closed snapshot warnings.

RESP2 array-family and RESP3 map-family reply shapes must match existing row
conversion: exact text and integers, scalar formatting, omitted unsupported or
NULL fields, list cardinality and duplicate-field behavior. Copy returned strings
from the owned frame. Bound parsing depth, reject malformed/trailing frames and
ignore legal RESP3 attributes without losing the attributed value.

Use `RawWriteToCmd` with its built-in no-retry behavior to fill a cursor-owned
buffer. Decode successful replies once; on a semantic error, rescan only the
already-owned frame to recover the cursor for cleanup. Reject transport errors
before inspecting partial bytes. Copy row strings before reusing the buffer,
retain at most 16 MiB capacity per cursor, discard larger frames after decoding,
and release retained capacity on Close/error. Native simple, blob and attributed
Redis errors retain their error classification. No global frame pool is used.
The bound includes ordinary 10,000-row pages: a measured synthetic 6.14-MB
frame grows to a 10-MiB buffer capacity. A 1-MiB bound discarded those buffers
on every page. Four retained cursors can hold up to 64 MiB; this is a per-cursor
bound, not a global concurrency or memory guarantee.

The first `RawCmd` implementation is a separately frozen experiment at
`fe23cbba0f67abc4e0843921af9e96e8096baaf3`. Its TPC-H Q1 profile exposed
allocation growth in the client's raw-frame assembly. Preserve that result
alongside the revised bounded-buffer pass; do not relabel it as the final design.

Compare baseline and changed revisions using identical frozen SQL, data, runtime
harness, server settings and resource limits on the same hosts. Keep optional
HASH batch reads disabled. Require full Arrow consumption and independent result
validation for all four engines on every query before reporting performance.
Record source pins, active QPF readbacks, RAM settings and all validation limits.
Keep infrastructure identifiers, credentials, license files and raw operational
artifacts private.
