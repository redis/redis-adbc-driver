# Intent

Requested 2026-12-02 (UTC) by the user ("work on all bugs", the open `bug` issues). Base: main `0bb7754c`, rebased onto `208a7c63`, which changes none of these files. Issue: [#759](https://github.com/redis/redis-adbc-driver/issues/759). See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Problem:
- **gofmt:** `gofmt -l go/` listed `go/infoschema_test.go`, a struct-field alignment unchanged since the 2026-10-26 import.
- **go vet:** `go vet ./...` failed on `live_ingest_creation_integration_test.go:235`, where `r := *st.(*statementImpl).conn.store` copies a `store` that holds a `sync.Mutex`.
- **No CI check:** no workflow ran either tool, so change records carried both as standing findings and new ones could hide behind them.

Outcome wanted: `gofmt -l` prints nothing, `go vet` passes, and CI fails if either regresses.

Scope: one test-file format, one test fix, one CI step and its workflow test. No driver change.
