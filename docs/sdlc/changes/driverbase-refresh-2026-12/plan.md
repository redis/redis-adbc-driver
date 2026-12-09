# driverbase-go refresh: plan and evidence

Date: 2026-12-09. Base: `c11c57aa` (main after #917; developed on `67ed66cf`). Status: verified locally; hosted CI and maintainer review pending.
See [intent](intent.md) and [specification](spec.md).

## Work

1. Compare `809dff5b62b1...7b9c174d19f1` upstream: `driverbase/connection.go`,
   `driver_info.go`, `statement.go`, `ffitemplate/_tmpl/driver.go.tmpl`, the
   module go.mod files and the sqlwrapper files. Confirm the driver does not
   import sqlwrapper and that `statementImpl` overrides `Bind`, `BindStream`
   and `Cancel`.
2. `go get .../driverbase@7b9c174d19f1 .../testutil@7b9c174d19f1`; `go mod tidy`.
3. Add `tableTypes` to `connectionImpl.GetTablesForDBSchema` and
   `snapshotObjects`, push the filter down, and update the three test callers.
   Replace the wrapper connection in `GetObjects` with `driverbase.EnumerateObjects`.
4. Add `TestGetTablesForDBSchemaTableTypes`
   (`go/table_type_filter_integration_test.go`).
5. `go run ./internal/cmd/ffitemplate -update`, then confirm that the patch
   diff drops only the `BindStream` hunk and that `pkg/driver.go` is unchanged.
6. Note in the [#655 spec](../driverbase-ffi-655/spec.md) that its `BindStream`
   row has ended and that #258 also did step (b) of driverbase-go#243.
7. Verify, record results and open a pull request.

## Results — 2026-12-09

macOS arm64 (Darwin 25.6). Module sums were fetched with
`GOSUMDB=sum.golang.org` verification. The tables below ran on `67ed66cf`
with Go 1.27.4. After the rebase onto `c11c57aa` (Go 1.27.5, #917's
dependencies), `go mod tidy` changed nothing, and these passed again: `go mod
verify`, build, the three vet runs, `gofmt -l`, the ffitemplate and genfunctions
checks, the unit pass, `make build adbc-cli` (both report go1.27.5), the
strict-pointer bridge gate, and the focused Software run (20 top-level tests,
0 failures) on a freshly created fixture. The full ordinary and snapshot
suites were not repeated after the rebase; PR CI runs both.

| Check | Result |
|---|---|
| `go mod verify` | All modules verified |
| `go build ./...`, `go vet ./...`, `go vet -tags driverlib ./pkg`, `go vet -tags driverlib,duckdb ./pkg` | Pass |
| `gofmt -l .`, `git diff --check` | Clean |
| `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...` | Pass (5 packages with tests); integration skips expected |
| `make build adbc-cli` | Pass; the `-X driverbase.infoDriverVersion` target still exists upstream |
| `go run ./internal/cmd/ffitemplate` | Pass after `-update`; before it, the old patch did not apply at `driver.go:1706` (the `BindStream` hunk) |
| `driver_local.patch` diff | Only the `BindStream` hunk removed, plus one hunk offset; `pkg/driver.go` unchanged |
| `go run ./internal/cmd/genfunctions -check` | Pass |
| `GOEXPERIMENT=cgocheck2 go test -count=1 -p 1 -race -gcflags=all=-d=checkptr=2 -tags driverlib ./pkg` | Pass |

Redis Software: a dedicated Compose project (`adbc-newton-257`, API port
19643, database port 16579) running the `redislabs/redis:latest` image pulled
on 2026-12-09. Redis 8.8.0, 3 shards, Search, TLS and ACL authentication.
`software-setup.sh` verified effective 4x QPF (6 Search workers, mnp routing,
32 connections) and the retained-control policy before each run below. The Mac
had 64% free memory at the start.

| Run | Result |
|---|---|
| Focused: the new test, declaration/metadata, BindStream ownership, cancellation, RBAC GetObjects filter and temp visibility tests | 21 top-level tests pass; 2 snapshot-only subtests skip |
| Mutation: `wantKind` forced to always true | `TestGetTablesForDBSchemaTableTypes` fails for every nonempty filter; restored |
| `make test-software` (all packages, `REDIS_SNAPSHOT_URI` unset) | Pass. Root package 1416 s. 1871 top-level passes, 0 failures, 467 skips: 334 need `REDIS_SNAPSHOT_URI`, 33 the Software cluster fixture, 7 Flex, 6 the API reader-lease gate, the rest opt-in profiles/diagnostics |
| Snapshot suite: `ci_go_suites.py run --suite snapshot`, shards 0–3 of 4 run one after another, race, `REDIS_SNAPSHOT_URI=$REDIS_URI` as in CI | Pass. 1004 tests; 895 pass, 109 skip (cluster fixture, Flex, API lease gate, opt-in profiles), 0 failures. Shards took 451, 361, 403 and 345 s. Includes `TestSharedSnapshotUnavailableObjects` and `TestSharedSnapshotMetadataAndSequentialReads` |

Not run locally:

- ADBC Python validation (`make validate`): wheel downloads from
  `files.pythonhosted.org` are blocked in the sandbox. PR CI's Test workflow
  runs it.
- Flex (`make test-flex-uri`) and the OSS Cluster API fixture: no dedicated
  Flex or cluster fixture for this checkout. On Flex, the new test skips only
  its materialized view, which Flex refuses. Views and tables are supported there.
- Linux amd64 and the ASAN/UBSAN probes recorded for #655: the C bridge is
  byte-for-byte unchanged.

Review: no actionable finding in the scoped diff. The pushdown uses the same
exact match as driverbase's post-filter, so results are unchanged; the test
checks this directly and through GetObjects. Each BindStream reference is
released once. Both fixtures were removed after their runs. Maintainer review is pending.
