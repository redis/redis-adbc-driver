# Plan and evidence: caller-stop sweeps for the remaining write paths

Related: [intent](intent.md), [specification](spec.md).

## Plan

1. Audit how callers classify the errors of metadata commands, and decide
   where a stopped caller's error can be mapped.
2. Extend `sweepCallerStops` with `run`/`setup` (package-level APIs, through
   a test-only dial hook) and `sourceWrites` (application-owned writes). Add
   sweeps for the managed DDL, application-owned writes and package-level
   APIs.
3. Run them on main without any fix and record each failing stop point and
   the command it preceded.
4. Map the leaking returns; rerun until every point maps.
5. Run every caller-stop sweep and the statement-timeout tests under `-race`,
   the related suites, the unit-only pass, `go vet` and `gofmt`.

Files: `go/cancel.go`, `go/database.go`, `go/ingest.go`, `go/hashcopy.go`,
`go/adopt.go`, `go/snapshot_operation_options.go`,
`go/statement_cancel_points_test.go`, `docs/snapshots.md`.

## Evidence — 2026-12-09

macOS arm64 client, Go 1.27.5. Dedicated Redis Software fixture from
`software-setup.sh` (Redis 8.8.0, 3 shards, Search; its 4x QPF and policy
gates passed before each run, through `software-setup.sh --exec`), single
endpoint, its own Compose project and ports, reached through the Docker
published port. `REDIS_SNAPSHOT_URI` was set to the fixture's `REDIS_URI`.
These are correctness checks, not performance measurements.

FAIL on `780b115d` (main) with only the new tests (`-count=1 -p 1`, no
`-race`). Stop points are given as cancel / deadline. Bare means
`*errors.errorString: context canceled` or `context.deadlineExceededError`.

| Subtest | Stop points | Failing points | Commands and errors |
|---|---|---|---|
| live `arrow_append` | 25 / 25 | 7–12 (both) | `HGETALL`, `HELLO`, `CLIENT`, `HELLO`, `FCALL_RO`, `SISMEMBER`: IO "live Arrow write stopped after 0 acknowledged rows; … context canceled" |
| API `prepare_copy` | 47 / 47 | 1, 2, 4, 22, 23, 25 (both) | catalog open `EXISTS`/`EXISTS`/`HGET` (bare), twice; `FT._LIST`: NOT_IMPLEMENTED "the Redis server does not provide the search (RediSearch) module: context canceled" |
| API `prepare_adopt` | 77 / 77 | cancel 1, 2, 4, 60–63, 68, 72–74; deadline 1, 2, 4, 60–62, 67, 71–73 | catalog open; private metadata copies (bucket clone, value ownership, fenced `FCALL`s); capture `SCAN`, `HMGET` (bare) |
| API `prepare_foreign` | 86 / 86 | cancel 1, 2, 4, 28, 63–66, 71, 74–76; deadline 1, 2, 4, 28, 63–65, 70, 74, 75 | catalog open; `FT.INFO`; private metadata copies; capture `SCAN`, `HMGET` (bare) |
| API `status` | 8 / 8 | 1, 2, 4 (both) | catalog open (bare) |
| API `resume` | 47 / 47 | 1, 2, 4 (both) | catalog open (bare) |
| API `abort` | 9 / 9 | 1, 2, 4 (both) | catalog open (bare) |

Already passing on main: managed `rename_column` (33 / 33), `create_index`
(57 / 58), `create_temporary_table` (53 / 55); live SQL `insert`, `update`,
`delete` (13 / 13 each); unmanaged SQL `insert`, `update`, `delete` (26 / 26
each) and `arrow_append` (28 / 28).

Resolver check (the finding in the spec): this run added the resolver
mapping and reverted the wraps of `registerSnapshotTemp` (PR #923),
`alterSnapshotTable` and `takeSnapshotOperation` (PR #924).
`TestManagedArrowCreateCallerStopAtEveryCommand`'s temporary `create`,
`create_append` and `replace` failed, and so did all three
`TestManagedAlterCallerStopAtEveryCommand` variants. Their failing points
included the resolver's own `HGETALL`, bucket-proof pipelines and `FCALL`s,
still bare. Only `TestManagedOperationCallerStopAtEveryCommand` passed. The
resolver mapping was then dropped, and the reverted wraps were restored
before the runs below.

PASS with the fix, `-race -count=1 -p 1`, one run of
`-run 'CallerStopAtEveryCommand|TestManagedStatementTimeout|TestStatementTimeout'`
(179.5 s; no skips, no race reports), with the same stop-point counts:
the three new tests above (14 subtests), every earlier sweep
(`TestManagedArrowCallerStopAtEveryCommand`,
`TestManagedArrowCreateCallerStopAtEveryCommand`,
`TestManagedDMLCallerStopAtEveryCommand`,
`TestManagedAlterCallerStopAtEveryCommand`,
`TestManagedOperationCallerStopAtEveryCommand`), `TestManagedStatementTimeout*`
(4 tests) and `TestStatementTimeout*` (3 tests).

PASS, related suites on the same fixture, run separately and sequentially
(`-count=1 -p 1`):

- Snapshot (`env -u REDIS_URI`, `-run 'Operation|Import|Adopt|Copy|Foreign|Live|Unmanaged'`):
  242 pass, 102 skip, 0 fail. The skips are tests for the ordinary suite
  (`REDIS_URI`), the Cluster API snapshot fixture and owned-Software checks.
- Ordinary (`env -u REDIS_SNAPSHOT_URI`, `-run 'Adopt|Copy|Live|Foreign|Hash|Open|Search'`):
  166 pass, 67 skip, 0 fail. The skips are snapshot-only and cluster-fixture
  tests.
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`
  (unit-only; integration skips expected), `go vet ./...`, `gofmt -l` (empty).

The fixture was torn down afterwards (no containers, volumes or networks of
its Compose project remain).

Not run: the OSS Cluster API fixture, the three-node snapshot cluster tests
(`TestSnapshotCluster*`), Flex (live tables are refused there), and the full
snapshot and ordinary suites (CI's shards cover them).

## Follow-ups

- `errorHook` (`go/timeout.go`) turns every command error into the bare
  context error once the caller's context is done. Mapping it there to
  CANCELLED/TIMEOUT with `57014` would cover every command at once and make
  the caller-level wraps unnecessary. But it would change the error type that
  every caller and five test files see. This is a maintainer decision.
- Unswept: live and unmanaged `replace` and `create` (`unmanagedReplaceProgress.failure`
  and unmanaged creation build an IO `adbc.Error` from a non-ADBC error the
  way `sourceIngestError` did, but no sweep reached them), `RegisterLiveHashes`
  and the other live administration functions, ADBC connection `Open`, and
  Flex mode.

## Review

Correctness: only context errors change, at the listed sites and API
boundaries. `adbc.Error` values, native replies and uncertain transport
errors keep their types; operation errors keep their handles; the
acknowledged-rows detail and message of source-write failures are unchanged;
nothing is retried or replayed. `testHookDialed` is nil outside tests and
costs one atomic load per dial. Security/data ownership: no key, ACL or
ownership path changed. Human maintainer review remains outstanding.
