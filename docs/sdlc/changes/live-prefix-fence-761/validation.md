# Validation

2026-12-07, on `main` `4a641e2f` plus this change (uncommitted at the time of the runs). See [intent](intent.md) and [spec](spec.md).

## Local (macOS, no Redis)

| Check | Result |
|---|---|
| `gofmt -l .` in `go/` | no files |
| `go vet ./...` | clean |
| `go generate .`, then `go run ./internal/cmd/genfunctions -check` | the manifest lists `liveCreateReserveLua`, `liveCreatePublishLua` and `liveCreateWithdrawLua`; the check passes |
| `env -u REDIS_URI -u REDIS_SNAPSHOT_URI -u REDIS_FLEX_URI go test -count=1 -p 1 ./...` | every package `ok`; the new integration tests skip without a URI |

## Redis Software RAM, CI's layout

- **Host.** One AWS EC2 m7i.4xlarge (us-west-2), Ubuntu 24.04, Docker. The tests ran on the host, against Docker published ports.
- **Fixtures.** Seven fresh `software-setup.sh` fixtures, each a dedicated Compose project with its own ports: Redis 8.8.0, 3 shards, Search. Setup refuses to finish without effective 4x QPF (active, scaling factor 4, 6 Search workers, `mnp` routing, 32 connections) and noeviction, and every fixture finished it.
- **Command.** As CI runs it: four snapshot shards with `-race` and `REDIS_SNAPSHOT_URI`, then three ordinary shards, through `software-setup.sh --exec python3 ../scripts/ci_go_suites.py run --suite <suite> --shard <i> --shards <n>`, then `ci_go_suites.py verify` over the seven reports.

| Run | Result |
|---|---|
| Snapshot shards 0–3 | `ok` (385 s, 430 s, 480 s, 396 s) |
| Ordinary shards 0–2 | `ok` (292 s, 305 s, 297 s) |
| `verify` | ordinary: 2,224 unique tests completed, 461 skipped (reported explicitly); snapshot: 992 completed, 107 skipped |
| The six new tests | all pass in the snapshot shards: `TestLiveCreateRechecksAfterReservation`, `TestLiveCreateClaimRefusesOverlap`, `TestLiveCreateClaimLostBeforePublication`, `TestLiveCreateClaimExpiry`, `TestLiveCreateConcurrentPrefix`, `TestLiveArrowCreateRefusesLivePrefix` |

The skips are the suites' usual opt-in and fixture gates; this change adds none.

### A first attempt that did not count

The first run of this layout (20:34Z) used a tarball made by macOS `tar`, which added AppleDouble `._*` files. The run failed for that reason alone:
- `ci_go_suites.py` read `._*.go` as Go source and failed to decode it, so all four snapshot shards stopped before running tests.
- Two source-scanning tests in ordinary shard 2 failed on `._adopt.go`: `TestFuncRegistryCoversEvaluator` and `TestModernRedisCommandContract`.

The results above are from a rerun (20:45Z–21:00Z) with the `._*` files removed.

## The fix reverted

The same tree, with `createLiveRegistration` changed back to `main`'s steps: the old reservation, no recheck after it, and the old publication. The two race tests then ran on snapshot fixture 0 (`go test -race -run '^(TestLiveCreateRechecksAfterReservation|TestLiveCreateConcurrentPrefix)$'`). Both fail, as on `main`:

```
live_create_claim_integration_test.go:127: second creator on race: was not refused after reserving: <nil>
--- FAIL: TestLiveCreateRechecksAfterReservation (0.27s)
live_create_claim_integration_test.go:289: round 0: 8 creators succeeded on [race:]
--- FAIL: TestLiveCreateConcurrentPrefix (0.38s)
```

This run's tree also had the `._*` files. They do not affect these failures: Go ignores files that start with `.`, and both failures are the tests' own race assertions.

## Not covered

- Flex: the claim functions and the recheck are mode-independent, and these tests ran on RAM only.
- Redis Cluster API endpoints: the claim hash lives in the metadata slot, as the registry does; no Cluster API fixture ran.
