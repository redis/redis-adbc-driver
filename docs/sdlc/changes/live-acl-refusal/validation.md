# Validation

2026-12-09; see [intent](intent.md), [spec](spec.md) and [plan](plan.md). Base: `main` `5349bccc`.

## Environment

- Client: macOS (Darwin 25.6.0, arm64), Docker Desktop published-port route.
- Reply-form probe: a throwaway `redis:8.8` OSS container with no published
  port, driven by `docker exec redis-cli`, removed afterwards.
- Software fixture: a dedicated `software-setup.sh` database in its own Compose
  project (`adbc-live-noperm`) and ports. Its setup reported Redis 8.8.0, 3
  shards, Search; its 4x QPF and eviction-policy gates passed, and `--exec`
  re-ran them before every test command below.

## Reply forms (Redis 8.8 OSS)

| User and call | Reply | Function ran? |
|---|---|---|
| `%R~app:*`, `+fcall`: `FCALL w1 1 app:1` | `NOPERM No permissions to access a key` | no |
| no `+fcall`: `FCALL w1 1 app:1` | `NOPERM User nofcall has no permissions to run the 'fcall' command` | no |
| `~*`, `+fcall +hset -hdel`: function `HSET` then `HDEL` | `ERR ACL failure in script: User nohdel has no permissions to run the 'hdel' command script: w2, on @user_function:2.` | yes: the `HSET` stayed applied |

## Unit tests (no server)

`go/live_acl_refusal_test.go`, `env -u REDIS_URI go test -count=1 -run 'TestLiveWrite(DirectACLRefusalIsDefinite|UnprovenACLReplyStaysUncertain)' .`

- On `main` (tests added, fix absent): `TestLiveWriteDirectACLRefusalIsDefinite`
  failed in all 12 subtests, each with `live … outcome is uncertain …: NOPERM …`,
  status `IO`, no SQLSTATE. `TestLiveWriteUnprovenACLReplyStaysUncertain` passed.
- With the fix: both passed. The first covers UPDATE and DELETE refused at the
  first and at the second row, and both reservations, for both top-level forms,
  and checks that no further FCALL is sent. The second checks that an in-function
  ACL failure, a driver-authored NOPERM, a wrapped, a joined and a non-native
  NOPERM, and a lost reply all stay uncertain at all four call sites.

## Integration test

`TestACLLiveReaderWritesRefusedDefinitely` (`go/live_acl_refusal_integration_test.go`):
an administrator registers `redis_live.it_acl_live` on two HASHes; a Software user
with the read-only profile plus `%R~adbc:{meta}:live:1:*`, `%R~it:acl:live:*` and
`+scan` reads the table, then runs keyed and unkeyed UPDATE and DELETE, SQL
`CREATE TABLE … WITH (prefix = …)` and Arrow `create`. Each must fail with
`UNAUTHORIZED` / 42501, say `refused by Redis ACL before it ran`, and leave the
source HASHes, the live registry and the creation claims unchanged.

| Fixture | With the fix | Classifier disabled (control) |
|---|---|---|
| Software RAM | passed (2.1 s) | failed at the first UPDATE |
| Software OSS Cluster API (`SOFTWARE_OSS_CLUSTER=1`, same project and ports after `redis-down`) | passed (2.6 s) | failed at the first UPDATE |

Both controls failed with `I/O: [redis] live UPDATE outcome is uncertain; earlier
row changes may have applied: NOPERM No permissions to access a key (SQLSTATE "")`,
the error the doctor-table-modes run observed. The classifier was restored
byte-for-byte after each control.

## Related suites

All through `software-setup.sh --exec`:

| Run | Software RAM | Software OSS Cluster API |
|---|---|---|
| `go test -count=1 -p 1 -run 'TestLive\|TestACL' -v .` | 68 passed, 19 skipped, 0 failed | 66 passed, 21 skipped, 0 failed |
| The 17 tests skipped there for `REDIS_SNAPSHOT_URI`, plus `TestSnapshotLive*`, with `REDIS_SNAPSHOT_URI` set to the same disposable database (`-run 'TestLiveCreate\|TestLiveArrowCreate\|TestLiveManaged\|TestLiveRebuild\|TestLiveSchema\|TestSnapshotLive'`) | 28 passed, 0 skipped | 28 passed, 0 skipped |

Other skips: `TestLiveHashPartitionProcessHelper` (subprocess helper) and
`TestLiveHashPartitionProfile` (opt-in profile) on both; on the Cluster API also
`TestLiveEvolutionRejectsPipelineReplyLoss` and
`TestLiveEvolutionIndexRefusalAndLostCleanup` (proxy client fault injection).
No test in `scripts/cluster_api_known_failures.txt` matches `Live` or `ACL`.

## Checks

- `gofmt -l .` in `go/`: no output. `go vet ./...`: no findings.
- Unit-only pass, `cd go && env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`:
  every package passed (`go` in 49 s).

## Not covered

- Flex: live tables in Flex mode arrived on `main` (flex-live-tables) after these
  runs. Their writes use the same `updateLiveRows`, `deleteLiveKeys` and
  reservation FCALLs, but no test here ran in Flex mode.
- MERGE: its wording in the Permissions paragraph follows from its write order in
  `go/dml.go`; no MERGE ran as the reader in these tests.
- Redis Community: the throwaway container checked reply forms only; the driver
  suites ran on Software, the default environment.
- INSERT, Arrow append rows and the other live error paths (publication,
  withdrawal, removal) were not changed.
- The whole default and Flex `REDIS_URI` suites; pull-request CI runs them.
- The fixture was removed after the runs.

## After merging `main` `be4a893e` (#930)

Merge commit `8e983106` merged without conflicts. It also brought `main`'s code
changes, including Flex live tables in `go/live.go`; this change's four call
sites are unchanged. The unit tests and docs checks below ran on the merged
tree. The Software fixtures were not rerun.

- `main` renamed the test helper `registerLiveOrSkipFlex` to `registerLive`
  (Flex now supports live tables), so the merged tree did not build its tests
  until the integration test used the new name.
- Docs: `python scripts/prepare_docs.py` (45 pages staged), `python -m mkdocs
  build --strict`, `python scripts/check_docs.py` (45 HTML pages verified) and
  `git diff --check`, all with `requirements-docs.txt` on Python 3.14: passed.
- `gofmt -l .` in `go/`: no output. `go vet ./...`: no findings.
- Unit-only pass, `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`:
  every package passed (`go` in 48 s), including both regression unit tests.
- A fresh dedicated `software-setup.sh` fixture (same project and ports; Redis
  8.8.0, 3 shards, RAM, QPF and policy gates via `--exec`), `-run
  'TestLive|TestACL'`: 69 passed, 19 skipped (17 for `REDIS_SNAPSHOT_URI`, a
  subprocess helper, an opt-in profile), 0 failed;
  `TestACLLiveReaderWritesRefusedDefinitely` passed. The fixture was removed.
