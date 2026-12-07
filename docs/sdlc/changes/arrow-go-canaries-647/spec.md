# Specification

2026-12-07; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Canaries

`TestArrowGoWorkaroundCanaries` in `go/arrow_go_workarounds_test.go` is built with cgo, since it uses `arrow/cdata`. Each subtest passes while the defect is present. When the defect is fixed, it fails with the upstream PR number and the workaround to remove.

| Subtest | Defect on v18.9.0 | Workaround it guards |
|---|---|---|
| `cdata_null_buffers` | A NULL array imported through C Data has 0 buffers, and `array.ValidateFull` fails with `expected at least 1 buffers for null, got 0` | NULL placeholder in `validateInputArray`/`validationData` (#1550) |
| `ipc_null_buffers` | The same, for an IPC-decoded NULL column | `retainedCanonicalNullBuffers` (#1550) |
| `cdata_map_null_key` | Importing a Map whose key header reports a NULL panics in the constructor | Map NULL entries/keys check in `pkg/input_preflight.c` (#1570) |
| `cdata_sliced_struct` | A sliced STRUCT C Data round trip loses values | Re-qualify #460 (#1600) |
| `cdata_sparse_union_short_child` | A sparse union child shorter than the parent panics in the importer | Sparse union child-length and duplicate type-code preflight. [apache/arrow-go#1696](https://github.com/apache/arrow-go/pull/1696) (2026-11-27, unreleased), which #647 does not list, fixes the short child on main. Its description says it also rejects duplicate type codes, which is untested here. The canary also fails if the importer starts silently accepting the input |

`cdata_null_buffers` and `ipc_null_buffers` also check that the driver's adaptation still accepts the array. The Map and union cases corrupt an exported `ArrowArray` header the way a foreign producer could, because the Go exporter validates Maps. They do this through an ABI-sized mirror struct, checked against `sizeof(ArrowArray)`. An importer panic is recovered and reported as an error, and an array left unmoved is released.

The Map canary's message records a pre-qualification finding. Without the preflight, `Bind` returns Arrow's `arrow.ErrInvalid` error through `errToAdbcErr`, which yields `StatusUnknown`, not `InvalidArgument`. So removing that check must also map the import error to keep the status contract.

## Outcome tests

These pass on v18.9.0 with the workarounds. They fail on v18.9.0 with the workarounds removed. They must still pass on the next release with the workarounds removed.

- `TestCImportedNullRoundTripValidation` (`go/arrow_validate_cdata_test.go`): real C Data export and import of a NULL array at the top level, sliced, empty, inside a struct, as a sliced child of a struct, and as list values. Each imported value equals its source and is accepted by `validateInputRecord`, and its per-node buffer counts are unchanged afterwards. The struct itself is never sliced, because that is #460.
- `TestRetainedPartitionIPCNestedNull` (`go/partition_retained_ipc_test.go`): a retained IPC record with NULL columns at the top level, inside a struct and as list values passes `preflightRetainedIPC` and `decodeRetainedIPC`, and equals the source.
- Existing: `TestRetainedPartitionIPCOutputTypesAndEmpty`, `TestCImportedRunEnd*`, and the Python `test_map_null_key_c_import_does_not_poison_driver` and `test_map_nullable_key_schema_c_rejected`. For sliced STRUCT, `benchmarks/ffi-release-gc/lifetime.py`.

`TestCImportedNullValidation` is the exception. It builds a NULL with zero buffers through the Go API (`array.NewData(arrow.Null, 3, nil, ...)`), not through C Data or IPC. Arrow Go main still rejects that in `ValidateFull`. Arrow Go's own `array.NewNull` and `NullBuilder` produce one buffer, so only hand-built data is affected. Pre-qualification shows that removing the placeholder entirely makes this test fail. At the release, the bump must either keep accepting zero-buffer NULL nodes from Go callers or reject them on purpose and change the test. The `cdata_null_buffers` canary message says so.

## Pre-qualification (not shipped)

On Arrow Go main `fdcab6733a1d` (pseudo-version `v18.9.1-0.20261204222442-fdcab6733a1d`), a scratch tree applies a removal patch:
- `validateInputArray` becomes `array.ValidateFull`;
- `retainedCanonicalNullBuffers` and its call are deleted;
- `has_nulls` and the Map NULL check are deleted from `pkg/input_preflight.c`, keeping the Map schema-flag checks and the union checks.

It then runs the canaries (before removal), the unit pass, the bridge gate, a shared library build, the C-boundary Python tests, a status probe for NULL Map keys, and the ownership probes. The results go in [validation](validation.md). The repository's `go.mod` is unchanged.
