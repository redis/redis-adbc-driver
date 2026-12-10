# Plan and evidence: caller stops in managed SQL DML

Related: [intent](intent.md), [specification](spec.md).

## Plan

1. Run #921's stop-at-every-command loop over managed INSERT, UPDATE, DELETE
   and MERGE, by cancel and by deadline.
2. Wrap each site it reports; rerun until every stop point maps.
3. Run the cancel-point and statement-timeout tests under `-race`, the unit-only
   pass, `go vet` and `gofmt`.

Files: `go/snapshot_candidates.go`, `go/statement_cancel_points_test.go`.

## Evidence — 2026-12-09

macOS arm64 client, Go 1.27.5. Dedicated Redis Software fixture from
`software-setup.sh` (Redis 8.8.0, 3 shards, Search; its 4x QPF gate passed
before each run), single endpoint, separate Compose project and ports, reached
through the Docker published port.

- FAIL on `fb79bf96` without the change:
  `TestManagedSQLCallerStopAtEveryCommand`. INSERT and UPDATE pass; DELETE
  (cancel at command 41, deadline at 46) and MERGE (cancel at 41, deadline at
  43) return bare `*errors.errorString: context canceled` and
  `context.deadlineExceededError`.
- PASS with the change, `-race`: `TestManagedSQLCallerStopAtEveryCommand`
  (cancel and deadline stop points: INSERT 49 and 49, UPDATE 51 and 52,
  DELETE 56 and 61, MERGE 58 and 60), `TestManagedArrowCallerStopAtEveryCommand`
  (append 58 and 58, replace 84 and 87), `TestManagedStatementTimeout*` and
  `TestStatementTimeout*`.
- PASS: `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`
  (unit-only; integration skips expected), `go vet ./...`, `gofmt -l`.
- Earlier, before rebasing onto #921, a probe of the same design also found
  that DELETE site. The full snapshot suite ran twice as one CI shard
  (`ci_go_suites.py run --suite snapshot --shard 0 --shards 1`, `-race`) with
  equivalent wraps at #921's four overlapping sites and this one: 1005 tests,
  896 pass, 109 skip, 0 fail each time. It was not rerun on the rebased tree;
  CI's shards cover that.

Not run: the OSS Cluster API fixture (CI runs it) and Flex. Not swept: see
the [intent](intent.md)'s exclusions.

## Review

Correctness: only `verify`'s pipeline error changes. Existing `adbc.Error`
values, including 40001 conflicts and unknown publication outcomes, pass
through `wrapRedis` unchanged; nothing is retried or replayed.
Security/data ownership: no key, ACL or ownership path changed. Human
maintainer review remains outstanding.
