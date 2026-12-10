# Plan

2026-12-09; see [intent](intent.md), [spec](spec.md) and [validation](validation.md).

## Files

- `go/live_acl_refusal.go`, `go/live.go`, `go/live_create_claim.go`,
  `go/live_ingest.go`, `go/sqlstate.go`.
- `go/live_acl_refusal_test.go`: fake native replies, no server.
- `go/live_acl_refusal_integration_test.go`: a read-only live reader on a real
  server.
- `docs/live-hash-tables.md` and this change record.

## Order

1. Read the four call sites and their functions; confirm the reply forms on a
   throwaway OSS Redis 8.8 container.
2. Add the unit tests and confirm they fail on `main`.
3. Add the classifier and the definite errors; `gofmt`, `go vet`.
4. On a dedicated `software-setup.sh` fixture (own Compose project and ports):
   run the integration test with the fix, and with the classifier disabled as a
   control; run `TestLive|TestACL`; repeat on the OSS Cluster API fixture mode.
5. Unit-only pass; record results in [validation](validation.md).
6. After #930 merged, merge `main` `be4a893e` into the branch and update the
   read-only-user paragraph of `docs/live-hash-tables.md#permissions`, keeping
   its `live evolve` clause and wording MERGE by its write order.
