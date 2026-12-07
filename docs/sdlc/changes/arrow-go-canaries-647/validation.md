# Validation

2026-12-07; base `4a641e2f`, Go 1.27.4, arrow-go v18.9.0. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Upstream state

- `gh release list -R apache/arrow-go`: the latest release is v18.9.0 (2026-11-16).
- On arrow-go main `fdcab6733a1d` (2026-12-04), #1421, #1550, #1570, #1600 and #1641 are all ancestors. `git tag --contains` lists no tag for #1550 or #1570. #1696 (`2a96f6b`, 2026-11-27) is also an ancestor and is in no tag.

## Pinned v18.9.0

- `go test -count=1 -run TestArrowGoWorkaroundCanaries -v .` passes on macOS arm64 and on Linux amd64. It also passes with `-race -gcflags=all=-d=checkptr=2` on both. The importer panics it records are `map array keys array should have no nulls` and, for the short sparse union child, `index out of range`.
- `TestCImportedNullRoundTripValidation` (6 shapes) and `TestRetainedPartitionIPCNestedNull` pass.
- Sensitivity: on v18.9.0, an `-overlay` that drops the NULL placeholder and the IPC NULL normalization makes every new case fail with `expected at least 1 buffers for null, got 0`, with Arrow's path prefixes (`field "n": `, `list values: `). `TestCImportedNullValidation` and `TestRetainedPartitionIPCOutputTypesAndEmpty` fail too.

## Pre-qualification on Arrow Go main (Linux amd64)

Host: one us-west-2 m7i.4xlarge, Ubuntu 24.04, Go 1.27.4. A scratch checkout of commit `67975b74` points `go.mod` at arrow-go main `fdcab6733a1d` (`v18.9.1-0.20261204222442-fdcab6733a1d`), followed by `go mod tidy`. The repository's `go.mod` is unchanged. Since `67975b74`, only canary failure messages and a docs link have changed.

With the workarounds in place:
- `go test -count=1 -run TestArrowGoWorkaroundCanaries -v .`: all five subtests fail, each naming the workaround to remove. The sparse union message was then updated to cite #1696, and the NULL messages to carry the Go-API finding below.
  - The Map import now returns `invalid: map array keys array should have no nulls`.
  - The short sparse union child returns `invalid: sparse union child 0 has length 1, expected at least 3` instead of panicking, from #1696.
- The unit pass (`env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`) fails only in `TestArrowGoWorkaroundCanaries`. Every other package is `ok`.

After `removal.patch` (5 files, 18 insertions, 89 deletions, including `go.mod`/`go.sum`):
- `gofmt -l` is empty, and `go vet ./...` and `go vet -tags driverlib ./pkg` are clean.
- These pass: `TestCImportedNullRoundTripValidation` (6 shapes), `TestRetainedPartitionIPCNestedNull`, `TestRetainedPartitionIPCOutputTypesAndEmpty` and the other retained IPC guards, `TestCImportedRunEndValidation`, `TestCImportedRunEndNestedValidation`, and `TestArrowLayout*`. The two storage-backed layout tests skip without Redis.
- The unit pass fails only in the canaries and in `TestCImportedNullValidation`. It fails with `arrow/array: expected at least 1 buffers for null, got 0` because that test builds a zero-buffer NULL through the Go API, which #1550 does not change. Real C Data and IPC input is fixed. The [spec](spec.md) and the `cdata_null_buffers` canary message now record that the bump must decide whether to keep accepting such arrays from Go callers.
- `GOEXPERIMENT=cgocheck2 go test -count=1 -p 1 -race -gcflags=all=-d=checkptr=2 -tags driverlib ./pkg`: ok.
- `make build`: ok.

Sliced STRUCT (#460), using the ASAN and UBSAN builds from [the #655 probes](../driverbase-ffi-655/validation.md):
- On v18.9.0, `lifetime.py` fails in `retained_rebind`: `struct` reads back `{'x': 0}` where `{'x': 1}` was bound.
- On arrow-go main, all 12 `lifetime.py` checks pass (256 iterations), with forced GC both kept and omitted. #460 can be re-qualified and closed at the release.

C-boundary Python tests ran against the pre-qualification library (removal applied, Arrow main), on a verified 4x QPF Redis Software 8.8.0 fixture. The selection was `pytest tests/test_arrow_interop.py tests/test_arrow_acceptance.py -k 'map_null_key or map_nullable_key or map_item_nullability or layout_inventory_c_bindings or normalized_layout_inputs or map_union or nested_map_union or output_layout_retained'`: 37 passed, 2 failed.
- Both failures are `test_map_null_key_c_import_does_not_poison_driver` (`[False]` and `[True]`). Arrow's importer now rejects the corrupted key itself, with `arrowarray struct has null bitmap buffer, but non-zero null_count 1`, so the test's `Map.*NULL` match fails. The driver stays usable: the follow-up query returns `[(1,)]`.
- `test_map_nullable_key_schema_c_rejected`, the Map/union layout tests and `test_output_layout_retained_batches` pass.

A status probe binds a NULL Map key and a NULL entries struct through `Bind` and `BindStream`:

| Library | `Bind` (keys, entries) | `BindStream` (keys, entries) |
|---|---|---|
| Branch (v18.9.0, preflight kept) | `INVALID_ARGUMENT`, `invalid Arrow Map: entries and keys must not be NULL` | `IO`, `failed to read ingest data: invalid argument: invalid Arrow Map: ...` |
| Pre-qualification (main, preflight removed) | `UNKNOWN`, Arrow's importer text | `IO`, Arrow's importer text |

Removing the Map NULL check therefore changes both `Bind`'s status and the error text. At the release, the removal must map the import error back to `INVALID_ARGUMENT` with a Map/NULL message, or keep the check. The canary message says so.

## Branch suites

The branch's own runs on the same host are in [the #655 validation](../driverbase-ffi-655/validation.md#linux-amd64-ec2): the unit pass, the strict bridge gate, the full Redis Software suite on 4x QPF (snapshot and ordinary shards), and ADBC validation (583 passed, 1 skipped, 0 failed).
