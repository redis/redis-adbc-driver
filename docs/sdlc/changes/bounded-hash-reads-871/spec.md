# Specification

See [intent](intent.md) and [plan](plan.md). Status: implemented and validated; see [validation](validation.md).

Eligible reads require a managed published snapshot pin owned by the store,
RAM mode, no writes/maintenance, at least eight input keys, and at most 128
projected fields. Canonical physical keys all share the existing `{meta}` slot;
external or mixed-slot input retains the original native reader.

Register `no-writes` and call `FCALL_RO` with explicit keys. Cap each invocation
at 128 rows, 64 KiB conservative request size and 256 KiB conservative reply
size. Send fields once. Return positional arrays plus confirmed prefix length.
Preserve binary strings, NULLs, duplicate fields/keys, identities and tombstones.
Do not parse numeric data in Lua. One oversized temporary HMGET row can exceed
the reply target; a confirmed empty prefix reads just that row with the original
reader, then continues. This is a reply bound, not a hard per-row memory bound.

Use go-redis NoRetry for the batch. Only direct top-level native NOPERM on every
command and the initial pipeline may fall back. Wrapped/composed errors, mixed
outcomes, transport errors, missing replies and inner function errors abort.
Never retry or repair unknown outcomes. Existing caller pin/visibility/row-ID
checks remain authoritative. The database option `adbc.redis.hash_batch_reads`
selects the transport for controlled A/B runs and is readable on the connection.
The public default is false because the EC2 transport experiment regressed broad
reads despite reducing command counts. Preserve the enabled experimental results.

Instrument top-level command types and pipeline dispatches without treating
pipeline count as packet RTT or wait time as server CPU. Measure same-binary
transport A/B for TPC-H Q1/Q9 and TPC-DS Q4/Q76 on identical loaded fixtures,
including RESP bytes, allocations, client/server CPU and concurrent PING latency.
Full native benchmarks must fetch and independently validate all 134 queries on
all four engines before a performance recommendation. Keep identifiers/secrets
and raw profiles/diagnostics private.
