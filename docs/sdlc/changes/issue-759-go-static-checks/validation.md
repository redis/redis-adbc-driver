# Validation

2026-12-02 (UTC), macOS arm64, Go 1.27.4. Base main `0bb7754c`, rebased onto `208a7c63`, which changes none of these files. See [intent](intent.md), [spec](spec.md), [plan](plan.md). Issue: [#759](https://github.com/redis/redis-adbc-driver/issues/759).

**Before (main):**
- `gofmt -l .` in `go/`: `infoschema_test.go`.
- `go vet ./...`: `live_ingest_creation_integration_test.go:235:10: assignment copies lock value to r: github.com/adbc-drivers/redis/go.store contains sync.Mutex`.
- `test_bridge_gate_fails_on_any_gofmt_output_or_vet_finding` against main's `test.yml`: fails, because the bridge job has no such step.

**After:**
- `gofmt -l .`: no output.
- `go vet ./...` and `go vet -tags driverlib ./pkg`: pass. `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go vet ./...`: pass.
- `python3 -m unittest discover -s scripts -p test_ci_parallel_suites.py -v`: 5 tests, OK.
- Unit-only pass, with every `REDIS_*` variable unset: `go test -json -count=1 -p 1 ./...` exited 0. 7 packages passed and 4 have no tests; 1,041 top-level tests passed and 1,054 skipped, the integration tests expected without Redis. This proves nothing about Redis compatibility.

**Not run:** the changed test case itself needs a snapshot fixture (`REDIS_SNAPSHOT_URI`); its change only removes a copy. The workflow step runs for the first time in this PR's CI.
