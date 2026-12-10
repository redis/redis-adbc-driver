# Plan and evidence: caller stops in managed ALTER and prepared operations

Related: [intent](intent.md), [specification](spec.md).

## Plan

1. Add an optional `check` to PR #923's `callerStopCase`, add temporary
   `create_append` and `replace` to its Arrow creation sweep, and add sweeps
   for the three ALTER variants and prepared operations, by cancel and by
   deadline.
2. Run them on main without the fix and record each failing stop point and
   the command it preceded (the hook records it).
3. Wrap each caller that returned the error bare; rerun until every point maps.
4. Run the new and existing cancel-point and statement-timeout tests under
   `-race`, the related ALTER/rekey/temporary/operation suites, the unit-only
   pass, `go vet` and `gofmt`.

Files: `go/snapshot_alter.go`, `go/snapshot_operation.go`,
`go/statement_cancel_points_test.go`.

This branch first targeted PR #922's head and also wrapped
`registerSnapshotTemp`; PR #923 merged the same wrap and a sweep for the Arrow
creation modes first, so the branch was rebased onto main, takes main's
`registerSnapshotTemp` and sweep driver, and keeps only what main lacks.

## Evidence — 2026-12-09

macOS arm64 client, Go 1.27.5. Dedicated Redis Software fixture from
`software-setup.sh` (Redis 8.8.0, 3 shards, Search; its 4x QPF and policy
gates passed before each run, through `software-setup.sh --exec`), single
endpoint, its own Compose project and ports, reached through the Docker
published port. `REDIS_SNAPSHOT_URI` was set to the fixture's `REDIS_URI`.
These are correctness checks, not performance measurements.

FAIL on `56a224d2` (main) with only the new tests, without the two driver
fixes (`-count=1 -p 1`, no `-race`): each listed stop returned a bare
`*errors.errorString: context canceled` or `context.deadlineExceededError`
(resume: the same inside `*redis.SnapshotOperationError`).

| Subtest | Stop points (cancel / deadline) | Failing points (both kinds) | Commands stopped |
|---|---|---|---|
| ALTER `definition_only` | 28 / 28 | 23, 24, 25 | bucket clone, value ownership, fenced descriptor `SET` (`FCALL`s) |
| ALTER `rewrite` | 47 / 47 | 31, 32, 33 | same |
| ALTER `rekey` | 70 / 72 | 28, 29, 30 | same |
| operation `resume` | 33 / 33 | 3, 4, 6 | metadata root `HGETALL`, bucket proof pipelines |

Already passing on main: Arrow temporary `create_append` (59 / 63) and
`replace` (82 / 85), operation `prepare_sql` (36 / 36), `prepare_arrow`
(39 / 39), `status` (1 / 1) and `abort` (2 / 2). The layout checks and
operation-state checks found nothing in that run.

PASS with the fix, `-race -count=1 -p 1`, one run of
`-run 'CallerStopAtEveryCommand|TestManagedStatementTimeout|TestStatementTimeout'`
(125.8 s; no skips, no race reports), with the same stop-point counts:

- `TestManagedAlterCallerStopAtEveryCommand`: definition_only, rewrite, rekey.
  Definition-only kept the prefix, index and lineage; rewrite and rekey
  replaced them exactly when they published.
- `TestManagedOperationCallerStopAtEveryCommand`: prepare_sql, prepare_arrow,
  status, resume, abort.
- `TestManagedArrowCreateCallerStopAtEveryCommand`, including the new
  temporary `create_append` and `replace`, and main's create 58 / 63,
  create_append 60 / 66, temporary create 58 / 61, temporary append 53 / 55.
- Unchanged: `TestManagedArrowCallerStopAtEveryCommand` (append 58 / 58,
  replace 84 / 87), `TestManagedDMLCallerStopAtEveryCommand` (INSERT 60 / 60,
  UPDATE 58 / 60, DELETE 56 / 60, MERGE 58 / 60), `TestManagedStatementTimeout*`
  (4 tests) and `TestStatementTimeout*` (3 tests).

PASS, related suites on the same fixture with the fix, run separately and
sequentially (`-count=1 -p 1`):

- Snapshot (`env -u REDIS_URI`, `-run 'TestSnapshot[A-Za-z]*(Alter|Rekey|Temp|Operation)'`):
  7 pass, 18 skip (the `TestSnapshotCluster*` tests need the three-node Cluster
  API fixture), 0 fail.
- Ordinary (`env -u REDIS_SNAPSHOT_URI`, `-run 'Alter|Rekey|Temp|Operation'`):
  86 pass, 27 skip (snapshot-only, cluster-only and Flex-only tests), 0 fail.
  Includes `TestSQLAlterTypeCancel`/`Close`/`LostLease` and the
  `TestSQLRekey*` and `TestSQLTemp*` tests. (Two of the 86 are the new ALTER
  and operation sweeps, whose subtests skip without `REDIS_SNAPSHOT_URI`.)
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`
  (unit-only; integration skips expected), `go vet ./...`, `gofmt -l` (empty).

The fixture was torn down afterwards (no containers, volumes or networks of
its Compose project remain).

Not run: the OSS Cluster API fixture and the three-node snapshot cluster
fixture (`TestSnapshotCluster*`, including the operation takeover tests that
match `takeSnapshotOperation`'s error text; CI skips them too without a
private license), Flex, and the full snapshot and ordinary suites (CI's
shards cover them).

## Observation (not changed)

In stopped `create`/`create_append` executions (permanent and temporary
targets, PR #923's cases and the new temporary `create_append`), go-redis
logs `connection pool: failed to dial after 5 attempts: use of closed network
connection` about once per stopped attempt from about stop point 21. An
earlier temporary probe on this branch named the command: a pipeline of
fenced `SREM`s that removes the new table's private prefix and index from the
workspace's registration sets is sent through the execution pool after the
stop has interrupted it, so it never reaches Redis. Its error is not
returned (each attempt still ends with `57014`) and the sweep finds no table,
pin or published change afterwards. The private outputs stay registered,
which should leave them to the workspace's abort and GC; that reclamation was
not checked separately. The append/replace/ALTER/operation/DML sweeps log
none. This is outside this change.

## Follow-ups

- `resolveSnapshotMetadataRead` and `ownSnapshotMetadataBucket`
  (`go/snapshot_metadata_cow.go`, `go/snapshot_metadata_build.go`) return
  go-redis and bare context errors (including one bare `ctx.Err()`). Every
  caller that returns a metadata command's error unwrapped can still leak a
  bare context error. Mapping it at the resolver needs an audit of how
  callers of metadata commands classify errors (uncertain outcomes, native
  refusals), so this change maps the two swept callers instead, as PRs #921
  and #923 did.
- Unswept: live and unmanaged writes, `RENAME COLUMN`, SQL `CREATE TEMPORARY
  TABLE`, `CREATE INDEX`, `PrepareCopyHashes`/`PrepareAdoptHashes`/
  `PrepareForeignIndexRefresh` and the package-level operation APIs.

## Review

Correctness: only the two listed returns change. Existing `adbc.Error`
values (40001 conflicts, unknown publication outcomes, the resolver's IO
diagnostics) pass through `wrapRedis` unchanged; takeover failure still runs
its cleanup; nothing is retried or replayed. The test-only `check` hook runs
after each run's state is read and before the shared assertions, and changes
nothing for existing cases. Security/data ownership: no key, ACL or ownership
path changed. Human maintainer review remains outstanding.
