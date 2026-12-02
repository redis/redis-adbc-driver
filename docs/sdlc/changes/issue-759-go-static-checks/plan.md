# Plan

2026-12-02 (base main `0bb7754c`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. Confirm both findings on main with Go 1.27.4.
2. `gofmt -w go/infoschema_test.go`; drop the dereference in the live replace test.
3. Add the CI step to the `bridge` job and its stub-tool test; confirm the test fails on main's workflow.
4. Update `docs/sdlc/validation.md` and `CLAUDE.md`.
5. Verify: `gofmt -l`, `go vet` (host and Linux without cgo), the workflow tests, and the unit-only Go pass.
