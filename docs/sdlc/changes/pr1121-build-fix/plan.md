# Plan and evidence

Date: 2026-12-14. Status: local validation passed, pending CI. Requestor and source are in
[intent](intent.md); the contract is in [specification](spec.md).

1. Reproduce the CI compiler failure locally before editing. Completed:
   focused `go test` failed with `undefined: compareNativeSumCoefficients`.
2. Add the exact comparator and regression coverage for all representation
   combinations, including promoted values that fit back into Decimal128.
3. Run focused tests, unit-only packages, shared-library build and CI vet modes.
4. Review exactness, input ownership and unchanged NULL/tie behavior; push the
   fix to the existing PR. Agent review is not maintainer approval.

Local validation on macOS arm64 (Go module toolchain 1.27.5):

- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: passed all packages;
  Redis-dependent tests skip without an endpoint.
- Focused comparator, native grouped Decimal Top-K, probe batch boundaries,
  wide probe refusal/gates and socket error draining tests: passed with `-race`.
- `make -C go build`: passed, including the version linker flag.
- `cd go && go vet ./...`, `go vet -tags driverlib ./pkg` and
  `go vet -tags driverlib,duckdb ./pkg`: passed.
- `gofmt -l .` within `go/` produced no paths; `git diff --check` passed.
- Local agent review found no additional issue in coefficient exactness,
  operand ownership, NULL placement or stable ties. No maintainer approval
  is inferred.

No Redis server tests or benchmarks were run. Redis-dependent integration tests
require a dedicated Redis Software fixture with verified 4x QPF; these unit-only
checks do not establish server compatibility or performance. Historical timings
in the PR remain historical.
