# Intent

Date: 2026-12-14. Requestor: repository user. Status: implemented and verified.

Implement wide HASH reads, guarded typed-columnar source ingestion, and filtered
segment top-K in the Arrow module and ADBC driver. Compare against the current
implementation on task-exclusive EC2 instances with active verified 4× QPF.
Automatically select every benchmark winner through fastest, with no additional
performance opt-in. See [contract](spec.md) and [plan/evidence](plan.md).

The frozen driver baseline includes the previous MULTI/EXEC fastest change on
parent `3538ccb4`; the module parent is `d109dfb`. Preserve earlier changes and
historical reports. Operational identifiers, policy, ownership and credentials
remain private.

Review: [driver draft PR #1163](https://github.com/redis/redis-adbc-driver/pull/1163)
and [internal module draft PR #101](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/101).
