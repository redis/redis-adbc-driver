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
`go/statement_cancel_points_test.go`, `docs/snapshots.md`. Second pass:
`go/pkg/driver.go` and `go/pkg/driver_local.patch`, `go/pkg/error_report.go`
and its test, `go/unmanaged_replace.go`, `go/unmanaged_ingest_source.go`,
`go/live_create.go`, `go/snapshot_import_spool.go`, `go/native_reader.go`,
`go/hashcheck.go`, `go/sweep.go`, `go/snapshot_import.go`, `go/live.go`,
`go/live_evolve.go`, `docs/driver-reference.md` and the FFI patch record
(`docs/sdlc/changes/driverbase-ffi-655/spec.md`). Third pass: `go/flex.go`,
`go/snapshot.go`, `go/statement_cancel_points_test.go`,
`go/flex_detect_test.go`, `go/snapshot_integration_test.go` and
`docs/driver-reference.md`.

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

## Evidence — second pass, 2026-12-09

Same client and a fresh fixture of the same kind (dedicated Redis Software
fixture from `software-setup.sh`, Redis 8.8.0, 3 shards, Search, 4x QPF and
policy gates passed through `--exec`, own Compose project and ports, Docker
published port, `REDIS_SNAPSHOT_URI` set to its `REDIS_URI`).

C boundary (unit, no Redis): `TestBoundaryReportsBareContextErrors` FAILED
before the `errToAdbcErr` hunk. Bare, wrapped and joined `context.Canceled`
and `context.DeadlineExceeded` were each reported as UNKNOWN with no SQLSTATE.
It passes after the hunk, and `TestBoundaryKeepsOtherErrors` passes before
and after. CI's form, `env -u REDIS_URI -u REDIS_SNAPSHOT_URI
GOEXPERIMENT=cgocheck2 go test -count=1 -p 1 -race
-gcflags=all=-d=checkptr=2 -tags driverlib ./pkg`, PASS. `go vet -tags
driverlib ./pkg` and `go run ./internal/cmd/ffitemplate` (after `-update`) PASS.

FAIL before the fix, with only the new tests (`-count=1 -p 1`, no `-race`).
Stop points are given as stopped / total:

| Subtest | Failing points (cancel; deadline) | Error |
|---|---|---|
| live `create`, `create_append` | 18 of 37; 18 of 37 (`FT._LIST`) | IO, the index check and the withdrawal joined: "FT._LIST failed: context canceled …; live reservation withdrawal outcome is uncertain …" |
| live `replace` | 9, 15, 16 of 67; same (`FT.INFO`, `HLEN`, `HGETALL`) | IO "live Arrow replacement stopped in preflight; …: context canceled" |
| unmanaged `create`, `create_append` | 32–34, 40–49 of 84; 36, 44–49, 51–54 of 82 | IO "… unmanaged creation may have left an application index or registration; inspect before retrying: context canceled" |
| unmanaged `replace` | 96–103 of 160; 96–104 of 160 | IO "unmanaged Arrow replacement stopped in registration; …: context canceled" |
| API `open`, `open_native_reader` | 2, 4 of 8 (both) | bare (`HELLO`, `CLIENT` while dialing) |
| API `inspect`, `sweep_preview`, `resume_live`, `unregister_live`, `evolve_live` | 1, 2, 4 (both) of 33, 16, 18, 21, 30 | bare (dialing) |
| API `register_live` | 1, 2, 4, 28, 29 of 34 (both) | bare (dialing, registry `FCALL`s) |
| API `refresh_foreign` | 18 of 144 (both), among 1–4 and 84–121 | bare (`EXISTS`, `HGET`, `HMGET`, `SCAN`, `ZRANGEBYLEX`, `FCALL`s), and once each IO "import journal directory is incomplete" at `ZCARD`/`HLEN` |

PASS with the fix, `-race -count=1 -p 1`, one run of
`-run 'CallerStopAtEveryCommand|TestManagedStatementTimeout|TestStatementTimeout'`
(295.2 s; no skips, no race reports). It covered all ten sweep tests (the five
from PRs #921–#924, the three of the first pass and the two above) plus the
seven statement-timeout tests. Stop counts match the runs before the fix,
except `refresh_foreign` by deadline: 145 here, 144 in the capture. The cause
of that one-command difference was not investigated.

PASS, related suites on the same fixture, run one after the other
(`-count=1 -p 1`):

- Snapshot (`env -u REDIS_URI`,
  `-run 'Unmanaged|Live|Foreign|Import|Sweep|Inspect|Native|Open|Replace|Spool|Adopt|Copy|Operation'`):
  297 pass, 117 skip, 0 fail (225.6 s). The skips:
  - 80 need `REDIS_URI` (ordinary suite);
  - 23 need the Cluster API snapshot fixture;
  - the rest are subprocess helpers, opt-in profiles and owned-Software checks.
- Ordinary (`env -u REDIS_SNAPSHOT_URI`,
  `-run 'Live|Inspect|Sweep|Native|Open|Foreign|Hash|Adopt|Copy|Search'`):
  214 pass, 80 skip, 0 fail (84.5 s). The skips:
  - 71 are snapshot-only;
  - 4 need the cluster fixture;
  - the rest are subprocess helpers and opt-in profiles.
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`
  (unit-only; integration skips expected), `go vet ./...` and `gofmt -l`
  (empty) passed. No server functions changed.

Not run: the OSS Cluster API fixture, `TestSnapshotCluster*`, Flex, the
Python ADBC validation suite (`make validate`), and the full snapshot and
ordinary suites (CI's shards cover them).

## Evidence — third pass, 2026-12-09

Same client (macOS, Docker published ports). Two dedicated fixtures, one
after the other, each with its own Compose project and ports:

- RAM: `software-setup.sh` (Redis 8.8.0, 3 shards, Search; 4x QPF verified
  at setup, policy and QPF gates passed again through `--exec`).
- Flex: `flex-setup.sh` (Redis 8.8.0, `bigstore_version` 2,
  `search_on_bigstore`, noeviction, 1 shard, QPF active at 4x, 6 Search
  workers). Runs used `REDIS_SNAPSHOT_URI` set to its endpoint and
  `REDIS_SNAPSHOT_FLEX=true`.

RAM, before any driver change: the new `TestHashCopyAdoptCallerStopAtEveryCommand`
and the `cancel_live_evolution` case passed on their first run. Stop points
per kind (cancel; deadline): each copy mode 50; `adopt_managed` 111; 117;
`adopt_unmanaged` 58; 63; `cancel_live_evolution` 23. With the
`CancelLiveHashEvolutionInSchema` wrap removed for one run, the case failed at
points 1, 2 and 4 for both kinds with bare context errors. The wrap was
restored.

Flex, before the third pass's fixes (`-race -count=1 -p 1`, the full sweep
pattern; 326 s, no race reports). 17 stop points failed:

| Subtests | Failing point (cancel and deadline) | Error |
|---|---|---|
| copy `create`, `append`, `replace`, `create_append`; `prepare_copy` | 21 (`FCALL_RO`) | IO "Flex capability probe permission check for adbc:flex-probe:… failed: context canceled" |
| `adopt_unmanaged` | 17 (`FCALL_RO`) | same |
| API `open`, `open_native_reader` | 2 (`FCALL_RO`) | same |
| `adopt_managed` | 104, deadline only (publication `FCALL`) | IO "snapshot write lease expired before publication" |

The ALTER `definition_only` and `rewrite` sweeps and the DDL `rename_column`
and `create_index` sweeps also failed: their unstopped run got Flex mode's
refusal (NotImplemented, `0A000`). That is a test gap, not a driver defect.

Captures, each failing before its fix and passing after:

- `TestFlexProbeCheckCallerStop` (unit): IO before the fix.
- `TestSnapshotPublicationAfterCallerStop` (Flex fixture): IO "snapshot write
  lease expired before publication" before the fix.

PASS with the fixes, `-race -count=1 -p 1`, `-run
'CallerStopAtEveryCommand|TestManagedStatementTimeout|TestStatementTimeout|TestSnapshotPublicationAfterCallerStop|TestSnapshotLostPublicationReply'`:

- Flex: 317.8 s, no race reports, no failures. 18 subtests skip, each after
  asserting Flex mode's refusal:
  - 4 ALTER/DDL sweeps (`ALTER TABLE` 3, `CREATE INDEX` 1);
  - 13 live-table cases (live HASH tables);
  - `refresh_foreign` (foreign indexes).
  `adopt_managed` stopped at each of 98 (cancel) and 104 (deadline)
  commands; each copy mode at 53.
- RAM: 337.2 s, 20 tests and 66 subtests pass, no skips, no race reports.

PASS, RAM, `env -u REDIS_URI`, `-count=1 -p 1`, `-run
'TestSnapshot|Publication|Publish|Operation'`: 396 tests and 554 subtests
pass, 0 fail (328.8 s). The 130 skips are the Cluster API snapshot fixture
(33 tests), the ordinary suite's `REDIS_URI` (14), Flex-only tests, owned-fixture
profiles and recovery orchestrators, and subprocess helpers.

Unit and static checks: `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test
-count=1 -p 1 ./...` (unit-only; integration skips expected), `go vet ./...`,
`go vet -tags driverlib ./pkg`, `go run ./internal/cmd/ffitemplate`, the pkg
test in CI's form and `gofmt -l` (empty) passed. No server functions changed.

Not run: the OSS Cluster API fixture, the Flex package suite
(`make test-flex-uri`), the Python ADBC validation suite and the full
ordinary suite. `configureSearch` changed only for a context error from the
permission check, which the unit test covers.

## Follow-ups

- `errorHook` (`go/timeout.go`) turns every command error into the bare
  context error once the caller's context is done. The second pass keeps it:
  cancellation, close and uncertain-outcome classification depend on that
  type. Mapping errors where they leave builders and public APIs, plus the
  C-boundary fallback, covers what callers see.
- The third pass swept what the second pass left (application-owned
  `CopyHashes`/`AdoptHashes` modes, `CancelLiveHashEvolution`, Flex mode).
  Still not swept: the OSS Cluster API fixture. Flex mode refuses live
  tables, foreign indexes, most `ALTER TABLE` and `CREATE INDEX`, so those
  sweeps assert the refusal there instead.
- A live creation stopped after its reservation keeps a building
  registration, because withdrawal runs on the stopped context. Its message
  says DROP TABLE or live unregister removes it. But by the code
  (`unregisterLive`), unregister keeps a building registration whose index is
  absent, because absence does not prove that a lost `FT.CREATE` never ran.
  That holds even when the creation stopped before sending `FT.CREATE`. This
  was not checked at runtime here (the sweep uses new names each run). The
  message, or withdrawal on a bounded cleanup context, would be a behavior
  change, not a status fix.

## Review

Correctness: only context errors change, at the listed sites and API
boundaries. `adbc.Error` values, native replies and uncertain transport
errors keep their types; operation errors keep their handles; the
acknowledged-rows detail and message of source-write failures are unchanged;
nothing is retried or replayed. `testHookDialed` is nil outside tests and
costs one atomic load per dial. Second pass: the C-boundary hunk changes only
errors that are not `adbc.Error` values and that wrap a context error.
`adbc.Error` values pass through first, as before. Replacement and creation
keep their phase, outcome and acknowledged details. The joined live-creation
message is unchanged. The journal check still reports a wrong count as
"incomplete". `errorHook` and every internal error type are unchanged.
Third pass: the probe change maps only a context error from the permission
check; other check errors stay IO, and nothing is created or resent. The
publication change applies only when the server refused publication (a
definite outcome) and the caller's context is done. Lost replies still
resolve the durable outcome, and an unknown outcome is still IO.
Security/data ownership: no key, ACL or ownership path changed. Human
maintainer review remains outstanding.
