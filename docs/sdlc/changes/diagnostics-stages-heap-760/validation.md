# Validation

2026-12-07, on `main` `4a641e2f` plus this change (uncommitted at the time of the runs). See [intent](intent.md), [spec](spec.md) and [plan](plan.md).

The branch was then rebased onto `main` `d237fe35`, which changed the OLAP harness (#869) and no Go files. The harness tests and the Go diagnostics unit tests were rerun after the rebase; the Redis runs below are from before it.

## Local (macOS, no Redis)

| Check | Result |
|---|---|
| `gofmt -l .` in `go/` | no files |
| `go vet ./...` | clean |
| `env -u REDIS_URI -u REDIS_SNAPSHOT_URI -u REDIS_FLEX_URI go test -count=1 -p 1 ./...` | every package `ok` |
| `go test -race -count=3 -run 'TestDiagnostics\|TestExecutionDiagnosticsLive' .` | `ok` |
| `python -m unittest discover -p 'test_*.py'` in `benchmarks/olap-release` | Before the rebase: 131 tests `OK`, 1 skipped. After it: 137 `OK`, 3 skipped, three runs in a row. The skips are the cgroup test's opt-in (`OLAP_HARNESS_CGROUP_TESTS`) and two optional-dependency tests from #869; all three skip on `main` too. |
| `go test -count=1 -run 'TestDiagnostics\|TestExecutionDiagnosticsLive' .`, after the rebase | `ok` |

The unit tests are listed in the [spec](spec.md#checks). They cover default-off, the stage bound and dropped count, concurrent plans, the heap-profile bound and format, heap profiles without a diagnostics file, an unusable heap directory, and option values. The harness tests cover the sanitized stages, profile validation before any engine, both routes, and an older driver's refusal.

## Redis Software RAM, CI's layout

- **Host.** One AWS EC2 m7i.4xlarge (us-west-2), Ubuntu 24.04, Docker. The tests ran on the host, against Docker published ports.
- **Fixtures.** Seven fresh `software-setup.sh` fixtures, each a dedicated Compose project with its own ports: Redis 8.8.0, 3 shards, Search. Setup refuses to finish without effective 4x QPF (active, scaling factor 4, 6 Search workers, `mnp` routing, 32 connections) and noeviction, and every fixture finished it.
- **Command.** As CI runs it: four snapshot shards with `-race` and `REDIS_SNAPSHOT_URI`, then three ordinary shards, through `software-setup.sh --exec python3 ../scripts/ci_go_suites.py run --suite <suite> --shard <i> --shards <n>`, then `ci_go_suites.py verify` (21:00Z–21:17Z).

| Run | Result |
|---|---|
| Snapshot shards 0–3 | `ok` (389 s, 412 s, 401 s, 482 s) |
| Ordinary shards 0–2 | `ok` (298 s, 337 s, 276 s) |
| `verify` | ordinary: 2,223 unique tests completed, 456 skipped (reported explicitly); snapshot: 987 completed, 107 skipped |
| `TestExecutionDiagnosticsAidsOptions` | passes in a snapshot shard (0.63 s) |
| Existing diagnostics tests | `TestExecutionDiagnosticsOptionPrecedence`, `TestPartitionExecutionDiagnostics`, `TestSQLExecutionDiagnosticsAndStreamTopK` and `TestExecutionDiagnosticsLive` pass |

The snapshot-fixture tests skip in the ordinary shards, as they do on `main`.

## Not covered

- Flex: the sampler and options are mode-independent, and the integration test ran on RAM only.
- A real OLAP harness query against Redis. The harness changes ran against its synthetic driver only, and no benchmark was rerun.
- The 10-second interval with 30 retained profiles: the tests shorten the interval and the bound.
- A pre-existing flake: `test_only_the_warmup_is_instrumented_and_the_record_is_whitelisted` looks for literals such as `1994` in the whole record, timing values included, so a timing that happens to contain those digits fails it. One run after the rebase failed that way in this change's new test, whose literal check now covers only the fields it adds. The older test is unchanged.
