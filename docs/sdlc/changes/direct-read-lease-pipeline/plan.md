# Direct-read lease checks in the row-read pipeline: plan and validation

Source/date/status: [intent](intent.md); contract: [specification](spec.md); evidence: [benchmark](../../../../benchmarks/direct-read-lease-pipeline/README.md).

1. Traced pin acquisition, the two direct-read checks (`checkKeys` in `scanIter.nextPage`), the final statement check and release. Complete.
2. Wrote `go/snapshot_direct_lease_pipeline_test.go` first. On `51afd10e` (with a temporary stub for the new eligibility function so the file compiled), the batch-shape, older-segment, cancellation and eligibility tests failed; the ineligible-path guard passed, as intended.
3. Added `directReadLeasePipelined` and `fetchSnapshotVisibleLeased` to `go/snapshot_delta.go`. The existing per-segment loop became `resolveSnapshotVisible`, which accepts pre-read newest-segment rows and reports whether it sent anything; `fetchSnapshotVisible` keeps its behaviour. Extracted `hashCommandValues` (`go/hash_batch_read.go`) and `hashValueRow` (`go/store.go`). Gated the read in `go/query.go`.
4. Checks, all on 2026-12-09:
   - `gofmt -l` clean; `go vet ./...` clean.
   - `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: all packages ok (integration tests skip without Redis).
   - `make -C go test-software` on a dedicated 3-shard Software fixture (Redis 8.8.0, verified 4x QPF, own Compose project and ports): all packages ok, 0 failures. 937 skips: 781 need `REDIS_SNAPSHOT_URI` and 48 the Cluster API fixture (both run below); the rest are Flex fixtures, opt-in profiles, subprocess helpers and other owned-fixture gates (denied-command ACL principals, an API reader-lease gate, recovery orchestration, server pause).
   - The CI snapshot suite on the same fixture after the ordinary suite, as one shard (`ci_go_suites.py run --suite snapshot --shard 0 --shards 1`, with `-race`): 1,011 top-level tests, 900 pass, 111 skip, 0 fail. Skips: 33 Cluster API (run below); the rest are Flex fixtures, opt-in profiles, helpers and the same owned-fixture gates.
   - Licensed three-node Cluster API fixture (`scripts/snapshot_software_cluster.py`, 3 primaries and 3 replicas, TLS, AOF, verified 4x QPF): `TestSnapshotCluster*` 36 pass, 4 skip (they need the separate failover, restart and RDB orchestration actions, not run). `TestSnapshotClusterManagedStatements` gained direct row-ID reads across three segments and passes; a throwaway, uncommitted build confirmed all four reads used the merged pipeline. The fixture, its private files and the license copy were deleted afterwards.
   - OSS: not run. The repository's OSS service has no ACL user, which the driver requires, and CI does not run it. The new unit tests check that the queued checks send the same arguments as the standalone ones for ordinary, restricted-reader and reader pins.
5. Re-measured with `TestSnapshotPointStageProfile` on a 1-shard 4 GiB 4x QPF fixture matching the earlier attribution: 28 runs, all passing. Round trips fell as specified. Linux single-segment hit median −0.042 ms (interval −0.092 to +0.003 ms). No median change for misses. Oldest-overlay p95 +0.28 ms (interval +0.07 to +0.62 ms), which coincides with the extra lease validation misses now pay. Fixture removed.

Result: correct and verified on single-endpoint and Cluster API Software. The latency gain on a same-host route is small, and multi-segment misses have a measured tail cost. Whether to keep this form, merge only the first check, or also queue the absence proof is a maintainer decision.

Review: pending; no PR opened.
