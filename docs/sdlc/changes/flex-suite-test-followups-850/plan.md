# Plan

2026-12-04. See [intent](intent.md), [spec](spec.md) and [validation](validation.md).

## Files

| File | Change |
|---|---|
| `go/flex-setup.sh` | Install the fixture certificate for `proxy` and `api` when either differs; verify `GET /v1/cluster` with `--cacert` |
| `go/alter_type_integration_test.go` | `attrTypes` shows aliased attributes; Flex-mode expectation with the TAG key mirrors |
| `go/rekey_kill_integration_test.go` | Flex-mode liveness bound for the child's boundary, with the measurement; elapsed-time log |
| `docs/driver-reference.md` | The Flex fixture's API certificate and the variables for the ACL tests |

## Order

1. On a dedicated local Flex fixture created by the unchanged script: record the
   API certificate, then run the ACL tests, `TestSQLAlterType` and
   `TestSQLRekeyKilled` from `main`.
2. Run the fixed script on that reused fixture, then again, then on a fresh
   fixture, checking the API with `--cacert` each time.
3. Run the same tests from the fixed tree on the fresh Flex fixture, then the
   rekey test from an uncommitted build that holds the child's boundary report
   past the snapshot lease.
4. Run the same tests from the fixed tree on a dedicated RAM Software fixture
   with verified 4x QPF.
5. `gofmt -l`, `go vet ./...`; record results in [validation](validation.md);
   remove the fixtures.
