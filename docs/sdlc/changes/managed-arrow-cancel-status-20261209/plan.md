# Plan and evidence: CANCELLED/TIMEOUT for stopped managed Arrow ingestion

Date: 2026-12-09. Base: `634a5d5f`. Status: implemented and locally verified;
ready for maintainer review. Requestor: Albert Wong. Author: Claude.
Related: [intent](intent.md), [specification](spec.md).

## Ordered work

1. Read the failed CI logs (runs 48401905930 and 48421757888, job
   `linux-arm64-software-cluster-snapshots-0`): both failures are a bare
   `context canceled`/`context deadline exceeded` at
   `statement_timeout_test.go:222`.
2. Add `TestManagedArrowCallerStopAtEveryCommand`, which stops the caller at
   each Redis command of a managed append and replace in turn, and confirm it
   fails before any fix.
3. Locate each leaking return from the command and stack at the failing stop
   points, and wrap it (`wrapRedis`, or `cancelled(ctx)` for the readiness
   wait). Leave `adbc.Error` values, including unknown publication outcomes,
   unchanged.
4. Verify on a disposable Redis Software fixture with verified 4x QPF, then
   gofmt, go vet and the unit-only pass.

## Files

- `go/snapshot_delta.go`, `go/sequence.go`, `go/snapshot_metadata_cow.go`,
  `go/snapshot.go`: wrap the leaking returns.
- `go/statement_cancel_points_test.go`: the regression and its test hook.
- This record.

## Verification

All checks below ran on 2026-12-09 on macOS (arm64) against a dedicated
disposable Redis Software 8.8.0 database: three active primary shards,
TLS/RESP3, noeviction, and verified active 4x QPF (6 Search workers, mnp
routing, 32 connections), read back from the management API. The fixture used
its own Compose project and ports, set up with `software-setup.sh` (the
`make -C go redis-up` script). The Software runs below used
`software-setup.sh --exec`, which re-verifies the QPF and noeviction gates.
These are correctness checks, not performance measurements. Operational
identifiers, credentials and raw logs stay private.

From `go/`, with `REDIS_URI` and `REDIS_SNAPSHOT_URI` pointing at that endpoint:

- **Before the fix**, `go test -count=1 -p 1 -run
  '^TestManagedArrowCallerStopAtEveryCommand$' -v .` failed. The append pass
  failed at 6 of its 58 stop points and the replace pass at 11 of its 84
  (cancel) and 87 (deadline) stop points, with bare `context canceled` /
  `context deadline exceeded` errors (`*errors.errorString`,
  `context.deadlineExceededError`). Stacks captured at those points located six
  of the eight returns in the [specification](spec.md#root-cause). The
  readiness wait and the Flex index GC wait in `validateSnapshotTables` were
  found by reading that function; no stop point lands inside a wait.
- **After the fix**, the same command passed in 12.6 s, covering every stop
  point of both modes.
- `go test -race -count=20 -p 1 -timeout=30m -run
  '^(TestManagedStatementTimeoutOptions|TestManagedStatementTimeoutCallerWins|TestManagedStatementTimeoutSQL|TestManagedStatementTimeoutArrow|TestStatementTimeoutApplicationOwnedModes|TestStatementTimeoutSessionDefaults|TestStatementTimeoutStreamLifetime)$' -v .`:
  passed, 140 runs in 129.3 s, with no skips and no race reports. This local
  host is faster than the arm64 CI runner, so these repetitions show no
  regression; the deterministic sweep is the reproduction.
- `go test -race -count=3 -p 1 -timeout=30m -run
  '^TestManagedArrowCallerStopAtEveryCommand$' -v .`: passed 3/3, 34.6 s.
- `python3 ../scripts/ci_go_suites.py run --suite snapshot --shard N --shards 4
  --report ...` (the CI step's command, with `-race`). Shard 0 holds
  `TestManagedStatementTimeoutArrow`, as in the failed CI job; shard 3 holds the
  new test in this branch's layout.
  - Shard 0: 252 tests, 225 passed, 27 skipped, 313.8 s.
  - Shard 3: 251 tests, 223 passed, 28 skipped, 396.1 s.

  All skips are environment-gated and unrelated to this change: snapshot
  cluster URI, Flex URI, opt-in profiles, owned-principal/ACL fixtures, and
  CLIENT PAUSE.
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI ... go test -count=1 -p 1 ./...`
  (fixture variables unset): passed in every package. Integration skips are
  expected there; it is not Redis compatibility evidence.
- `gofmt -l .`, `go vet ./...` and `git diff --check`: clean. The relative
  links and anchors in this record resolve.

Not run: snapshot shards 1 and 2, the ordinary suite, the OSS Cluster API and
Flex fixtures, the ADBC validation suite and ClickBench. No server functions
changed, so the generated function inventory is unaffected. On 2026-12-09 the
same test also failed on PR #919's head in snapshot shard 0 on both attempts,
under a different shard layout, so the race is not specific to one layout.

## Review decision

Agent self-review against [REVIEW.md](../../../../REVIEW.md) found no actionable
findings. Correctness/lifecycle: only error mapping changed; `adbc.Error`
values, including 40001 conflicts and unknown publication outcomes, pass
through `wrapRedis` unchanged, aborts and pin release are untouched, and nothing
is retried or replayed. Security/data ownership: no key, ACL or ownership path
changed. Intent/evidence: the checks above match the specification. Human
maintainer review remains outstanding; this is not approval to merge.

## Follow-ups

SQL DML (`INSERT`/`UPDATE`/`DELETE`/`MERGE`) and the other managed Arrow modes
(`create`, `create_append`, temporary targets) share some of these helpers but
were not swept. A sweep with the same hook could find other unwrapped returns
on those paths.
