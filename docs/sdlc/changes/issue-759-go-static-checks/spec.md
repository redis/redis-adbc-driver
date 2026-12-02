# Spec

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

- **Formatting:** `go/infoschema_test.go` is `gofmt`-formatted.
- **The copied lock:** the `other_registration` case of `TestSnapshotLiveArrowReplaceScopeRefusals` uses the statement's `*store` directly. `readLiveRecord` has a pointer receiver and the case only reads, so nothing needed the copy.
- **CI:** the Test workflow's `bridge` job runs a "Go formatting and vet" step in `go/` before the C bridge test. It fails when `gofmt -l .` prints anything or exits non-zero, and on any finding from `go vet ./...` or `go vet -tags driverlib ./pkg`. The `bridge` job already feeds the required `linux-*` aggregate checks, and runs once per architecture, so vet also sees each architecture's files.
- **Workflow test:** `scripts/test_ci_parallel_suites.py` runs that step's shell with stub `gofmt` and `go`. Clean output passes and runs both vet commands. Formatting output, a `gofmt` error, and either vet failing each fail the step.

Unchanged: the frozen benchmark Go sources outside `go/`, which are not part of the module.
