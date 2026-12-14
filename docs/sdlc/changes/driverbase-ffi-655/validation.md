# Validation

2026-12-07; base `4a641e2f`, Go 1.27.4, arrow-go v18.9.0, driverbase pin `809dff5b62b1`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Template diff

Upstream `ffitemplate/main.go -prefix Redis` was run at the pin and at driverbase-go main `0abc45230fde`, with `gofmt` standing in for `goimports` and C formatting skipped.
- Pin and main differ only in #258's `BindStream` hunk. It is the only template commit since the pin.
- Before this change, the pin's output differed from `go/pkg/driver.go` in 156 lines. That included the `warn` case split and the `setErr`/`fmtErr` merge.
- After this change, the remaining 13 hunks are exactly the table in the [spec](spec.md). `ffitemplate`'s in-process render plus `driver_local.patch`, reverse-applied to `driver.go`, gives a file byte-identical to the upstream generator's output at the pin.
- The check passes in fetch mode (about 1 s) and with `-template`. It fails with a diff after a one-character edit to `createHandle`. Against the main template it fails with `patch failed: driver.go:1706`, the #258 overlap, which is expected until the pin moves. `-update` is stable: two runs give identical patches.

## Log level regression

`go test -count=1 -tags driverlib -run TestLogLevelFromEnv ./pkg` before the fix:

```text
--- FAIL: TestLogLevelFromEnv/warn: logger is not limited to level WARN and above
--- FAIL: TestLogLevelFromEnv/WARN: logger is not limited to level WARN and above
```

After it, all eight subtests pass.

## Local (macOS arm64)

- `gofmt -l .`: empty. `go vet ./...` and `go vet -tags driverlib ./pkg`: clean with the template's `setErr`/`fmtErr`.
- `go test -count=1 -tags driverlib ./pkg`: ok.
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`: every package `ok` (main package 35.6 s). Integration tests skip without `REDIS_URI`.

## Linux amd64 (EC2)

Host: one us-west-2 m7i.4xlarge, Ubuntu 24.04, Go 1.27.4, Docker 29.1.3, Python 3.14 with PyArrow from PyPI. Owner-tagged, SSH from one client address only; terminated after the runs. Tested commit: `67975b74`. Since then, only canary failure messages and a docs link have changed.

- `gofmt -l .`: empty. `go vet ./...` and `go vet -tags driverlib ./pkg`: clean.
- `go run ./internal/cmd/ffitemplate`: `pkg/driver.go = driverbase-go 809dff5b62b1 template + pkg/driver_local.patch`.
- `GOEXPERIMENT=cgocheck2 go test -count=1 -p 1 -race -gcflags=all=-d=checkptr=2 -tags driverlib ./pkg`: ok.
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`: every package `ok` (main package 45.0 s).

### Ownership probes

`benchmarks/ffi-release-gc/build.py --sanitizer {address,undefined}` built two libraries per configuration:
- baseline: the current bridge, with 4 `runtime.GC()` calls;
- candidate: `patches/omit-forced-gc.patch`, with 0 calls.

The configurations are Arrow Go v18.9.0 and arrow-go main `fdcab6733a1d` (`--arrow-source`). The probes ran on Python 3.14.10 with PyArrow 26.0.1, `LD_PRELOAD` of GCC's `libasan`/`libubsan`, `ASAN_OPTIONS=detect_leaks=0:abort_on_error=1` and `UBSAN_OPTIONS=halt_on_error=1:print_stacktrace=1`.

| Arrow Go | Sanitizer | `run.py --correctness-only` (baseline, candidate) | `lifetime.py` (baseline, candidate) |
|---|---|---|---|
| v18.9.0 | ASAN | 7 checks pass, 7 pass | fail, fail: sliced STRUCT (#460) in `retained_rebind` |
| v18.9.0 | UBSAN | 7 pass, 7 pass | fail, fail: the same #460 assertion |
| main | ASAN | 7 pass, 7 pass | 12 checks pass (256 iterations), 12 pass |
| main | UBSAN | 7 pass, 7 pass | 12 pass, 12 pass |

No log contains an AddressSanitizer or UndefinedBehaviorSanitizer report. Each `lifetime.py` failure is the same value assertion, `{'x': 0}` read where `{'x': 1}` was bound, and it occurs with the forced GC kept and omitted alike. Because the assertion stops `lifetime.py`, the complete 12-check runs come only from Arrow main. On macOS arm64, `build.py --race --checkptr --cgo-check` builds of the same commit gave the same result on v18.9.0: `run.py` passes 7 checks for both libraries, and `lifetime.py` fails at #460 for both.

This is evidence for the upstream removal (step (c) of driverbase-go#243): omitting the four calls changes no probe outcome. It does not remove them here. Step (b) is still unstarted upstream, and the driver keeps them until it regenerates from a template that has all three steps.

### Redis Software suite and ADBC validation

The suite used the CI layout from `scripts/ci_go_suites.py`. Four snapshot shards ran in parallel, then three ordinary shards. Each shard had its own detached worktree of `67975b74`, its own Compose project and ports, its own `TMPDIR`, and a fresh `make redis-up` fixture: Redis Software 8.8.0, 3 shards, Search, RAM, noeviction. The client was on the same Linux host, over Docker published ports on localhost. `software-setup.sh` printed "ready" for every fixture only after its effective 4x QPF gate passed (`scaling_factor` 4, 6 Search workers, `mnp` routing, 32 connections). `--exec` reran the gate before each run.

- Snapshot shards 0–3: `ok` (main package 461.7 s, 421.9 s, 381.4 s, 389.1 s).
- Ordinary shards 0–2: every package `ok` (main package 263.7 s, 298.5 s, 287.8 s).
- `ci_go_suites.py verify`:
  - ordinary: 2221 unique tests completed, 455 skipped;
  - snapshot: 986 unique tests completed, 107 skipped.

  Every skip is reported explicitly. Wall time was 19 min 25 s.
- `make validate` (ADBC validation, `make build` library) on the ordinary-0 fixture: 583 passed, 0 failed, 1 skipped (`Driver does not support transactions`), 3 subtests passed.

Cost: one on-demand m7i.4xlarge for about 0.85 h, roughly $0.69 including its 150 GiB gp3 volume. The instance and its security group were deleted after the reports were copied back.
