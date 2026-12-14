# Managed point-read stage attribution: plan and validation

Source/date/status: [intent](intent.md); contract: [specification](spec.md).

1. Reused the existing point profile's command categorizer and harness; traced the round trips of one statement to `acquireSnapshotMode`, `validateSnapshotMetadataAndPin`, `resolveSnapshotMetadataRead`, `validateSnapshotSegments`, `fetchSnapshotVisible`, `snapshotPin.valid` and the pin heartbeat release. Complete.
2. Added only `go/snapshot_point_stage_profile_test.go`. No production file changed. `gofmt -l` and `go vet .` were clean; without the opt-in variable the test skips.
3. Started a dedicated single-shard Software fixture with its own Compose project and ports, raised it to 4 GiB and re-verified active 4x QPF, six Search workers, mnp routing, 32 connections, noeviction and TLS through the management API.
4. The first two macOS runs included about 0.7 ms of hook bookkeeping in each statement. Deferring stack symbolization (second run) did not reduce it; the likely remaining cost is the shared categorizer, which scans the registered Redis Function bodies on each FCALL. The final source times that bookkeeping so it can be subtracted. Both earlier runs are retained under `earlier-versions/` and excluded from the summary.
5. Final source: one macOS published-port run and three Linux network-namespace runs, each 160 samples, all passing with every execution pool reused and no overlapping round trips. The macOS overlay cases reproduced the documented published-port delay; the Linux route did not.
6. Archived compressed observations, provenance with source/binary hashes, client OS and route, a reproducible summarizer and its CSV. Removed the fixture container and network.

Result: the descriptor lookup chain is 3 of 11 round trips and 17–18% of a single-segment point read on the Linux route (25% on the macOS route). Pin and lease round trips are about 45%. This bounds, but does not demonstrate, a descriptor cache's saving. Human maintainer approval is outstanding.

Review: pending; no PR opened.
