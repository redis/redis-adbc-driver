# Intent

2026-12-04. Requestor: Albert Wong. Author: Claude. Base: `42ef6b47`.
Status: diagnosed; no code change. See [specification](spec.md),
[plan and evidence](plan.md) and [PR #810](https://github.com/redis/redis-adbc-driver/pull/810).

The user asked to fix the red runs on the repository's Actions page. Main was
already green at `8c4bbe25`: the 2026-12-04 nightly Test and Release binaries
runs passed, and so did the Documentation run for that merge. Three PR runs had
failed:

- [#801](https://github.com/redis/redis-adbc-driver/pull/801) (amd64) and
  [#804](https://github.com/redis/redis-adbc-driver/pull/804) (arm64), ordinary
  shard go-0: `TestAdoptIndexFailure`, "failed private index not reclaimed".
  `64227bad` ([#802](https://github.com/redis/redis-adbc-driver/pull/802))
  already fixed this on main.
- [#793](https://github.com/redis/redis-adbc-driver/pull/793) (arm64), snapshot
  shard 1: `TestSQLCancel/union` returned 3.38 s after its cancel, against a
  1 s bound. This record covers that failure.

Record why the #793 failure was a degraded runner, not a driver regression, so
that a later failure of the same test can be compared against this one. Change
no production code, test assertion, timing bound or workflow.
