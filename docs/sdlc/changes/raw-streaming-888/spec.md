# Specification

Dated 2026-12-07 America/Los_Angeles (2026-12-08 UTC). Status: original benchmarking and cleanup complete. Upstream #4512 merged on
2026-12-08; the temporary replacement has been removed in favor of its canonical
merge commit. Fresh checks are tracked in [canonical integration](canonical-integration.md)
and PR #892; human driver review remains outstanding.
See [intent](intent.md) and [plan](plan.md).

The managed raw transport must retain NoRetry, ordinary client hooks and same-node
cursor routing. Never replay or fall back after any response is consumed. Check
transport outcome before parsing; preserve native simple/blob/attributed errors,
RESP3 attributes, scalar/list/null/duplicate-field behavior and exact binary,
NUL, decimal and int64 values. Decoded rows/Arrow values own their bytes across
later frame reuse. Keep the existing 16-MiB retained-capacity bound and release
exceptional frames on errors/Close. Preserve cursor-ID recovery, lost-reply,
context/owner/deadline cancellation, maintenance-pool reuse, pins and worker
admission for ordinary and partition readers.

The frozen pre-upgrade source is main `48a639b6b1800caeae59500f57fc1465cc1024cf`,
after merged #887/#890, using go-redis v9.24.0. Upstream v9.24.1 still uses
`io.CopyN` per streaming bulk, despite improving whole-frame RawCmd growth.
Evaluate that released alternative with actual TCP before selecting a fix.
The original experiment used contribution commit
`9705f6c02587c7ea2ef69e0bafc6b5f10dfbe2aa`, based on v9.24.1, because its
unmerged PR-only commit could not resolve under the canonical module. Those
historical measurements retain the exact temporary replacement and provenance.
[go-redis #4512](https://github.com/redis/go-redis/pull/4512) has now merged as
`fb01e370b5085782ef778e5566a18af3175f0157`. The current integration must require canonical
`v9.24.2-0.20261208160805-fb01e370b508`, with no `replace` directive or
contribution-fork checksum. Rerun relevant tests and CI before making the driver
PR ready. The canonical merge contains additional upstream changes since the
benchmark base; do not relabel the old benchmark as canonical-pin performance.
See [canonical integration](canonical-integration.md).

Isolate dependency upgrade effects: retain the original native pass, add a
v9.24.1-only control, and compare the selected streaming change against that
same-version control. Use unchanged data/SQL, the six-file runtime harness,
transport, affinity, memory caps, worker counts and correctness tolerance.
Require fresh Software RAM/4x QPF pre/post proofs and full independent multiset
validation for one warm-up and three timed complete fetches per query/engine.
Keep native C Arrow timings separate from profiled Go executions and fresh
client-memory controls. Report CPU, allocation bytes/objects, memory/buffer
capacity and tail/server effects with their actual scopes and every regression.

Keep deployment identifiers, credentials, internal policy/owner records,
commercial licenses and raw operational logs/profiles private. Human maintainer
review is required before merging; no approval is inferred from agent tests.

See [validation](validation.md), [driver PR #892](https://github.com/redis/redis-adbc-driver/pull/892),
and [upstream PR #4512](https://github.com/redis/go-redis/pull/4512).
