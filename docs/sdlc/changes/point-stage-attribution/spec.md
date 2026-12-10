# Managed point-read stage attribution: specification

Source/date/status: [intent](intent.md). The opt-in test `TestSnapshotPointStageProfile` runs only with `REDIS_POINT_STAGE_PROFILE` set and `REDIS_SNAPSHOT_URI` pointing at an exclusively owned, disposable Software database.

Measure complete public Go SQL point reads: statement creation, planning, full Arrow fetch, release and close. Each statement must acquire and return the connection's reusable execution pool as in production; record whether the pool was reused and keep production background compaction on its own unhooked pool. Add one innermost go-redis hook to the connection client and the execution pool client. Time each command or pipeline, record its command-category shape and raw program counters after the timed interval, and symbolize only after the statement. Alternate attributed and plain samples, and measure the hook's own bookkeeping so it can be subtracted.

Cases: a three-row managed table read by row ID as a single-segment hit and miss, then the same table after one DELETE and one UPDATE (exactly three segments, verified) as a newest-image hit and an oldest-image hit. Eight warmups and 40 samples per case. Check every result's Arrow types and exact rows, including int64 extrema, values above 2^53, NULL, empty string, absence and overlay visibility; fail on any mismatch. An independent `HGETALL` control runs outside the statement timer.

Record only case labels, command categories, package-qualified driver function names, timings and runtime versions. Fail if the payload contains a URI scheme, the snapshot key prefix or the control key. Never publish SQL, keys, values, endpoints, credentials or native IDs. The offline summarizer assigns stages from function names and rejects overlapping round trips, earlier diagnostic versions and samples whose pool was not reused.

Verify Software 4x QPF, Search workers, routing, connections, memory and eviction policy before running. Record client OS and network route for both the macOS published-port route and a Linux client sharing the server container's network namespace. Remove the fixture afterwards.

Review: pending; no PR opened.
