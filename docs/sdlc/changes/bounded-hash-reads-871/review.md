# Review

Date: 2026-12-07. Agent self-review; no human approval or merge decision inferred.
See [intent](intent.md), [spec](spec.md), [plan](plan.md) and
[PR #879](https://github.com/redis/redis-adbc-driver/pull/879).

## Correctness and lifecycle

Reviewed both positional and map callers. The change only replaces physical
projected-value acquisition; existing pin, newest-segment, row-ID, tombstone,
projection and Arrow ownership checks remain in the original callers. Binary
strings, NULLs and duplicate fields/keys remain positional, without Lua numeric
conversion. Request/reply/row limits are per invocation. One temporary oversized
row is an explicit exception to the reply target, with only a confirmed zero
prefix permitting a single native row fetch.

Reviewed initial direct NOPERM fallback, mixed outcomes, populated replies with
pipeline errors, wrapped/joined native errors, Nil, malformed envelopes, late
refusals, NoRetry and cancellation. Unknown outcomes abort without replay. The
retained execution store inherits the option. Canonical row-key escaping keeps
all eligible declared keys in the existing metadata slot; external/mixed-slot
keys use the original path. No live OSS Cluster API benchmark was performed.

## Security and data ownership

The generated function is no-writes/FCALL_RO, declares every physical key and
issues only HMGET. Native inner errors receive a distinct wrapper so they cannot
select top-level refusal fallback. No EVAL/SCRIPT fallback, writes, unmanaged
row adoption or ownership changes were introduced. Raw profiles, SQL-bearing
diagnostics, credentials, Redis Software license files, infrastructure IDs and generated remote
commands remain private; public profile collection whitelists numeric metrics
and rejects identifiers/private paths in symbol-level reports.

## Intent, design and evidence

The original enabled experiment regressed broad reads despite fewer wire
commands. The public option therefore defaults to false; experimental results
must remain visible alongside the final default run. This is an implemented
opt-in evaluation, not a recommended default optimization. Native suite results
and same-binary profiles are separate because profiling perturbs timings and
uses Go Arrow rather than the C Arrow allocator in the native harness.

Synthetic stream fixtures were extended for FCALL_RO. The old HMGET-specific
Nil regression explicitly retains its transport, and the new batch-specific
uncertainty tests reject Nil. Integration read observers count every submitted
batch key, preserving the original no-read and candidate-bound assertions.
The focused SQL test confirms actual batch use, exact decimals, updates/deletes,
and corruption refusal on verified Software RAM/4x QPF.

Complete native result counts, settings/source audits, final check outcomes and
cleanup evidence are recorded in the linked validation report when complete.
Maintainer review remains outstanding.
