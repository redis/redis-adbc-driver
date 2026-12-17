# Benchmark dependency verification

Recorded 2026-12-16 against `4dbdb903`. See the [intent](intent.md) and [specification](spec.md).

1. Query the repository's open Dependabot alerts for the affected module and patched versions.
2. Run `go get github.com/jackc/pgx/v5@v5.9.2` and `go mod tidy` in `benchmarks/direct-copy-arrow`.
3. Verify the dependency graph and run the benchmark module's checks.

Go 1.27.5 on macOS arm64 resolved pgx v5.9.2. `go mod verify` passed and `go mod tidy -diff` was clean. All eight benchmark unit tests passed with `go test -count=1 -v ./...`. `go vet ./...` and
`go build ./...` also passed. Tidy dropped the unused indirect `golang.org/x/crypto` requirement. No live database benchmark was run.

Maintainer review and GitHub's alert rescan are pending.
