# Specification

Dated 2026-12-07 America/Los_Angeles (2026-12-08 UTC). Status: experimental
implementation and all benchmark/correctness validation, data review,
publication checks and cleanup complete. Human review, upstream acceptance and
temporary replacement removal remain outstanding; driver #892 stays draft.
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
An upstream contribution is proposed in
[go-redis #4512](https://github.com/redis/go-redis/pull/4512), exact commit
`9705f6c02587c7ea2ef69e0bafc6b5f10dfbe2aa`, based on v9.24.1. Canonical Go
module lookup rejects this unmerged PR-only commit through both the public
proxy and direct resolution. The review-only benchmark candidate may therefore
use an exact temporary replacement to the contribution branch. This is not a
released upstream dependency. Keep the driver PR draft, record the replacement
and compiled module provenance explicitly, and remove the replacement in favor
of an accepted canonical upstream commit before the driver PR becomes ready or
merges. Introduce no permanent fork, vendored dependency or borrowed-buffer API.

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
