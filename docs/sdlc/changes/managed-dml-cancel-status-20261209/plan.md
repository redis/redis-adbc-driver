# Plan and evidence: CANCELLED/TIMEOUT for stopped managed SQL DML and Arrow creation

Date: 2026-12-09. Base: `a46e1fa3` (PR #921's head, on `634a5d5f`). Status:
implemented and locally verified; ready for maintainer review after PR #921.
Requestor: Albert Wong. Author: Claude.
Related: [intent](intent.md), [specification](spec.md).

## Ordered work

1. Factor PR #921's per-stop-point loop into `sweepCallerStops`, add the
   target-state checks and the stopped command's name and stack to the hook,
   and keep PR #921's append and replace cases on it.
2. Add `TestManagedArrowCreateCallerStopAtEveryCommand` (`create`,
   `create_append`, temporary `create` and `append`) and
   `TestManagedDMLCallerStopAtEveryCommand` (INSERT, UPDATE, DELETE, MERGE),
   and confirm which fail before any fix.
3. Locate each leaking return from the command and stack at the failing stop
   points, and wrap it with `wrapRedis`. Leave `adbc.Error` values, including
   40001 conflicts and unknown publication outcomes, unchanged.
4. Verify on a disposable Redis Software fixture with verified 4x QPF, then
   run the CI snapshot shards under `-race`, gofmt, go vet and the unit-only
   pass.

## Files

- `go/snapshot_candidates.go`, `go/snapshot_temp.go`: wrap the leaking returns.
- `go/statement_cancel_points_test.go`: the shared sweep, its hook and the
  three tests.
- This record.

## Verification

All checks below ran on 2026-12-09 on macOS (arm64) against a dedicated
disposable Redis Software 8.8.0 database: three shards, TLS/RESP3,
noeviction, and verified active 4x QPF (6 Search workers, mnp routing, 32
connections), read back from the management API. The fixture had its own
Compose project and ports, set up with `software-setup.sh` (the script behind
`make -C go redis-up`). The shard runs used `software-setup.sh --exec`, which
checks the QPF and noeviction gates again. These are correctness checks, not
performance measurements. Operational identifiers, credentials and raw logs
stay private.

From `go/`, with `REDIS_URI` and `REDIS_SNAPSHOT_URI` pointing at that endpoint:

- **Before the fix**, `go test -count=1 -p 1 -run
  '^(TestManagedDMLCallerStopAtEveryCommand|TestManagedArrowCreateCallerStopAtEveryCommand)$' -v .`
  failed with bare `context canceled` / `context deadline exceeded` errors
  (`*errors.errorString`, `context.deadlineExceededError`):

  | Case | Stop points (cancel / deadline) | Leaking points | Command |
  |-|-|-|-|
  | DML INSERT | 60 / 60 | none | |
  | DML UPDATE | 58 / 60 | 1 / 1 | ZCARD directory check (`verify`) |
  | DML DELETE | 56 / 60 | 1 / 1 | ZCARD directory check (`verify`) |
  | DML MERGE | 58 / 60 | 1 / 1 | ZCARD directory check (`verify`) |
  | Arrow `create` | 58 / 63 | none | |
  | Arrow `create_append` | 60 / 66 | none | |
  | Arrow temporary `create` | 58 / 61 | 4 / 5 | `registerSnapshotTemp`'s SADD and the metadata copy-on-write it runs (HGETALL, a metadata pipeline, three FCALLs) |
  | Arrow temporary `append` | 53 / 55 | none | |

  The first DML run, without compaction draining, also showed that DELETE's
  per-run setup INSERT reaches the 8-segment admission limit (40001), so the DML
  test drains compaction between runs.
- **With PR #921's four driver fixes reverted**, the refactored
  `TestManagedArrowCallerStopAtEveryCommand` still failed at 6 append and 11
  replace stop points for each stop kind (58 append and 84/87 replace points),
  the counts PR #921 recorded. The refactor kept its detection.
- **After the fix**, `go test -count=1 -p 1 -run
  '^(TestManagedArrowCallerStopAtEveryCommand|TestManagedArrowCreateCallerStopAtEveryCommand|TestManagedDMLCallerStopAtEveryCommand)$' -v .`
  passed in 63.6 s, with the same stop-point counts and every point covered.
- `go test -race -count=3 -p 1 -timeout=30m -run` with the same three tests:
  passed 9/9 in 275.6 s, with no race reports.
- `python3 ../scripts/ci_go_suites.py run --suite snapshot --shard N --shards 4
  --report ...` (the CI step's command, with `-race`), for all four shards,
  because the directory check runs in every multi-segment managed scan. In this
  branch's layout shard 0 holds `TestManagedStatementTimeoutArrow`, shard 1 the
  DML sweep, shard 2 the Arrow create sweep and `TestManagedStatementTimeoutSQL`,
  and shard 3 the append/replace sweep.
  - Shard 0: 253 tests, 223 passed, 29 skipped, 1 failed:
    `TestSQLRekeyConcurrentWriters/no_compaction_in_flight`, "timed out waiting
    for writer progress" (its writer gets 5 s for five INSERT+UPDATE rounds on a
    3000-row table). See the rerun below.
  - Shard 1: 251 tests, 224 passed, 27 skipped.
  - Shard 2: 252 tests, 224 passed, 28 skipped.
  - Shard 3: 251 tests, 226 passed, 25 skipped.

  All skips are environment-gated and unrelated to this change: snapshot
  cluster URI, Flex URI, opt-in profiles, owned-principal/ACL fixtures, and
  CLIENT PAUSE.
- `TestSQLRekeyConcurrentWriters` rerun alone (`-race -count=5`, through
  `software-setup.sh --exec`): passed 5/5, with `no_compaction_in_flight` at
  1.3–1.7 s compared with 8.9 s in the failing shard run. Shard 0 rerun in full:
  253 tests, 224 passed, 29 skipped. The failure is the timing-dependent writer
  wait recorded earlier in #661, here under `-race` while another session's
  fixture shared the Docker VM. The changed returns sit on error branches only,
  and the writer's statements do not fail on them.
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI -u REDIS_FLEX_URI -u REDIS_ADMIN_URI
  go test -count=1 -p 1 ./...`: passed in every package. Integration skips are
  expected there; it is not Redis compatibility evidence.
- `gofmt -l .`, `go vet ./...` and `git diff --check`: clean. The relative
  links and anchors in these records resolve.

Not run: the ordinary suite, the OSS Cluster API and Flex fixtures, the ADBC
validation suite and ClickBench. No server functions changed, so the generated
function inventory is unaffected. SQL `CREATE TEMP TABLE` takes the fixed
`registerSnapshotTemp` return but was not swept. Unmanaged, live and Flex-mode
statements, connection Close and temporary-schema cleanup were not swept.

## Review decision

Agent self-review against [REVIEW.md](../../../../REVIEW.md) found no actionable
findings. Correctness/lifecycle: only error mapping changed, on error branches;
`adbc.Error` values, including 40001 conflicts and unknown publication
outcomes, pass through `wrapRedis` unchanged. No scan caller checks for the
native context error, and the sibling ZMSCORE pipeline in the same merge
already wrapped its error. Aborts, pins and publication are untouched, and
nothing is retried or replayed. Security/data ownership: no key, ACL or
ownership path changed. Intent/evidence: the checks above match the
specification. Human maintainer review remains outstanding; this is not
approval to merge.

## Follow-ups

None required by this change. A sweep with the same helper could cover SQL
`CREATE TEMP TABLE`, temporary-table DML and Flex mode if those paths change.
