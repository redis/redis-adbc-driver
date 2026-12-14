# Dependency refresh specification

Date: 2026-12-09. Base: `67ed66cf`. See [intent](intent.md) and [plan](plan.md).

## Contract and boundaries

- The Go module requires Go 1.27.5. CI and release builds read the `go`
  directive (`go-version-file`, and the release builder's `GO_VERSION`), so
  no other compiler pin changes. CLAUDE.md names the new version.
- Refresh Go modules with `go get -u -t ./...`, then restore driverbase and
  testutil to `809dff5b62b1` and run `go mod tidy`. go-redis stays on its
  pseudo-version, which is newer than the latest tag (v9.24.1). Arrow Go, ADBC,
  protobuf and uuid are already current.
- regexp2 v2.14.0 fixes negated character-class category checks, bounds case
  folding, drops input text from timeout errors and rejects some identity
  escapes only under ECMAScript|Unicode. The ARE layer compiles with
  `regexp2.RE2` only.
- Python: raise the pandas (3.1.2), Polars (2.2.0) and SQLAlchemy (2.1.10)
  floors; pin DuckDB 2.0.1 in the `test` extra and the acceptance runner, the
  version the standalone extension already ships. The scanner action accepts
  any 2.0.x release, but its build cache key changes. Raise pgdiff's psycopg
  floor to 3.3.10 and refresh its lockfile.
- Terraform AWS provider 6.73.0 → 6.75.0 within `~> 6.0`, retaining darwin_arm64,
  linux_amd64 and linux_arm64 checksums.
- GitHub Actions: setup-uv v10.2.0 → v10.4.2; align the remaining
  `checkout@v6` and `upload-artifact@v6` steps with the v7 used elsewhere.

## Acceptance and risks

Go unit tests, vet, module verification and the shared-library/CLI builds pass
on Go 1.27.5; Terraform validates; hosted CI covers Software integration, the
Python suites and analytics. Report every check not run.

Risks: indirect gRPC/OpenTelemetry updates, regexp2 matching fixes affecting
ARE results, and Python minor releases changing integration behavior. Existing
tests cover these; do not weaken assertions or broaden skips to pass them.
