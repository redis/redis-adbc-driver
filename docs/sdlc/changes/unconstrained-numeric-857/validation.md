# Validation

Date: 2026-12-04. Source base: `c50b50a8` (`main`). Tested tree: this change
as an uncommitted working tree on `c50b50a8`. Author: Claude. Requestor:
Albert Wong. Status: focused and affected suites verified locally; the
complete Software suite and ADBC validation were not run (below); human review
pending. See [intent](intent.md), [spec](spec.md) and [plan](plan.md).

## Environment

macOS 26.7.3 on arm64, Go 1.27.4, Docker 29.10.1 with Docker Compose. Image
`redislabs/redis:latest` (`sha256:679d117a…293e6`). The fixture is
`software-setup.sh`'s RAM database with its own Compose project and ports:
Redis 8.8.0, 3 shards, Search, TLS, ACL user and password, noeviction. Every
run went through `software-setup.sh --exec`, which verifies effective 4x QPF
and the noeviction policy through the management API before it runs the
command. The client ran on the macOS host over the Docker published-port
route. No timing is claimed.

## Failing first

The new integration tests on a copy of `main` (`c50b50a8`), with one shim
declaring `OptionStringUnconstrainedNumeric` so the file compiles (the unit
tests call functions that exist only with the change, so they were not run
there):

`go test -count=1 -p 1 -v -run 'UnconstrainedNumeric' .`

All seven ordinary tests fail: `TestSQLUnconstrainedNumericIssueQueries`,
`…Rounding`, `…ExecuteSchema`, `…Streams`, `…ReturningAndParams`,
`…ConnectionOption` and `TestPartitionUnconstrainedNumeric`, each with
`Not Implemented: [redis] Unknown database option
'adbc.redis.unconstrained_numeric'`.

## Checks and results

1. Unit-only pass: `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: all
   packages `ok`. Without `REDIS_URI`, integration tests skip, so this pass
   does not show Redis compatibility. `gofmt -l .` prints nothing, and
   `go vet ./...` passes.
2. New tests with the change, ordinary fixture: the eight ordinary tests
   (the seven above and `TestLiveHashPartitionUnconstrainedNumeric`) pass.
   They cover the issue's requests with `NUMERIC(38,16)`:
   - `1.0 / 3` returns `0.3333333333333333`.
   - A result with 22 integer digits is returned, and one with 23 fails with
     `22003`.
   - `ExecuteSchema` reports `decimal128(38,16)`, the type of the batches and
     of empty results, for every #832 refusal case.
   - A streamed result is returned as a stream.

   Each query is compared with the same query cast by hand (rows, executed
   schema and `ExecuteSchema`). The tests also cover `NUMERIC(38,9)`,
   `RETURNING`, multi-parameter results, connection-level setting and unsetting,
   `GetTableSchema` of a view, and live and retained partitions read on a
   connection without the option.
3. New tests with the change, snapshot fixture (`REDIS_SNAPSHOT_URI=$REDIS_URI`,
   run separately): `TestSnapshotUnconstrainedNumeric` and
   `TestUnmanagedPartitionUnconstrainedNumeric` pass. Removing the
   `declareNumericResult` call from `snapshotPartitionReader` made the snapshot
   test fail, which shows it reads through that path. The call was then
   restored.
4. Affected ordinary suites: every ordinary test whose name matches
   `Numeric|Decimal|Partition|Stream|Returning|ExecuteSchema|Schema|View|Param|Empty|Union|SetOp|Distinct|Cast`,
   with `REDIS_PARTITION_SCAN_CAP=2147483648`:
   - Result: 311 passed, 0 failed, 65 skipped.
   - 49 of the skips need `REDIS_SNAPSHOT_URI`, and all 49 ran in check 5.
   - The other 16 are opt-in profiles (6), subprocess helpers (5), and tests
     needing a fixture this environment does not have (5). Those fixtures are
     `REDIS_SNAPSHOT_CLUSTER_URI` (2), an owned unlimited policy fixture,
     permission to change Search configuration, and the Software API reader
     lease model gate.
5. Affected snapshot suites: the 162 tests matching the same families that
   `scripts/ci_go_suites.py` assigns to the snapshot shards, run with
   `REDIS_SNAPSHOT_URI=$REDIS_URI`:
   - Result: 152 passed, 0 failed, 10 skipped.
   - Skipped, needing another fixture: `REDIS_SNAPSHOT_CLUSTER_URI` (2), an
     owned unlimited policy fixture, permission to change Search configuration,
     and the Software API reader lease model gate.
   - Skipped as opt-in profiles: `REDIS_AGG_PROFILE_QUERY`, live HASH
     partitions, unmanaged partitions.
   - Skipped as subprocess helpers (2).
6. Shared library: `make -C go build` succeeds.

## Not run

- **Complete Software suite** (`make -C go test-software`, or the CI shard
  layout). Without the option, the change adds only early returns and
  descriptor checks that accept every existing descriptor form (unit test
  `TestPartitionDescriptorUnconstrainedNumeric`). Checks 4 and 5 cover the
  code paths it touches. Pull-request CI runs the complete suites.
- **ADBC validation** (`make -C go validate`). The fixture's `SSL_CERT_FILE`
  points `uv` at the test CA, so `uv` could not verify PyPI. Installing the
  dependencies first, without that variable, was refused because this
  environment's managed network allowlist excludes `files.pythonhosted.org`.
  Where PyPI is reachable, a possible route, not tried here:
  `cd go/validation && env -u SSL_CERT_FILE uv sync`, then
  `UV_NO_SYNC=1 make -C go validate` through `software-setup.sh --exec`.
  Success is zero failures, with skips reported.

## Limitations

- An item wrapped in the cast is no longer a plain column for the top-K
  partitioned-aggregate, GPU and select-top-K shortcuts, so such queries take
  the general path, as the same query with a hand-written cast does. Results
  are unchanged; no performance is claimed.
- A `UNION ALL` whose inner nodes have value-dependent columns still
  materializes, as before.
- Nested fields (`ARRAY`, `ROW`, `array_agg`) keep the `decimal256(76,16)`
  fallback. The issue leaves this open for the owner.
- In a mixed-version deployment, an older driver refuses partition descriptors
  that carry the new `unconstrained_numeric` field.
