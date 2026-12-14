# Dependency refresh plan and evidence

Date: 2026-12-09. Base: `67ed66cf`. Status: partly verified locally; hosted CI and maintainer review pending.
See [intent](intent.md) and [specification](spec.md).

## Work

1. Survey current versions: PyPI JSON metadata, `go list -m -u all`,
   `go.dev/dl/?mode=json`, GitHub releases for actions, the Terraform AWS
   provider and Redis, and the docker-library tag list.
2. Set `go 1.27.5`; run `go get -u -t ./...`; restore driverbase/testutil to
   `809dff5b62b1`; `go mod tidy`. Update CLAUDE.md's toolchain note.
3. Raise the Python floors and DuckDB pins; refresh pgdiff with `uv lock --upgrade`.
4. Update the AWS provider with backend-disabled `terraform init -upgrade`, then
   `terraform providers lock` for darwin_arm64, linux_amd64 and linux_arm64.
5. Update setup-uv and align the remaining v6 checkout/upload-artifact steps.
6. Verify, record results and open a pull request.

## Selected versions

| Dependency | Previous | Selected |
|---|---|---|
| Go toolchain | 1.27.4 | 1.27.5 |
| regexp2 | v2.13.0 | v2.14.0 |
| golang.org/x/text | v0.44.0 | v0.45.0 |
| OpenTelemetry (indirect) | v1.47.0 | v1.48.0 |
| gRPC (indirect) | v1.85.0 | v1.85.1 |
| x/net, x/sys, x/mod (indirect) | v0.63.0, v0.50.0, v0.43.0 | v0.65.0, v0.51.0, v0.44.0 |
| klauspost/compress, lz4, xxh3 (indirect) | v1.20.4, v4.1.33, v1.1.0 | v1.20.5, v4.1.35, v1.2.0 |
| pandas / Polars / SQLAlchemy floors | 3.1.1 / 2.1.0 / 2.1.9 | 3.1.2 / 2.2.0 / 2.1.10 |
| DuckDB test and acceptance pin | 2.0.0 | 2.0.1 |
| pgdiff psycopg | 3.3.9 | 3.3.10 |
| Terraform AWS provider | 6.73.0 | 6.75.0 |
| astral-sh/setup-uv | v10.2.0 | v10.4.2 |
| checkout / upload-artifact stragglers | v6 | v7 |

Other indirect Go updates (genproto, x/exp, x/tools via x/exp, OTLP proto,
backoff v5 → v7 via the OTLP exporters) are recorded in go.mod/go.sum.
driverbase, Mage, Kestra, the Redis OSS image, major action versions and
benchmark pins are unchanged for the reasons in the [intent](intent.md).

## Results — 2026-12-09

macOS arm64. Go 1.27.5 was fetched through the Go toolchain mechanism with
`GOSUMDB=sum.golang.org` checksum verification. No Redis service was configured;
integration skips are expected and do not establish live Redis compatibility.

| Check | Result |
|---|---|
| `go version` with the new go.mod | go1.27.5 darwin/arm64 |
| `go mod verify` | All modules verified |
| `go vet ./...` | Pass |
| `env -u REDIS_URI -u REDIS_ADMIN_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...` | Pass (5 packages with tests) |
| `make build adbc-cli` (from `go/`) | Pass; `go version` reports go1.27.5 for the dylib and the CLI |
| `terraform validate`, `terraform fmt -check -recursive` | Pass |
| `uv lock --upgrade` (pgdiff) | Only psycopg/psycopg-binary changed |
| `git diff --check` | Clean |

Not run locally:

- `govulncheck`: the auto-mode permission check refused running it outside
  the sandbox, and `vuln.go.dev` is outside the sandbox's network allowlist.
- pgdiff harness tests and the Python suites: wheel downloads from
  `files.pythonhosted.org` are blocked in the sandbox, and the unsandboxed
  install was refused. The pgdiff workflow is manual (`workflow_dispatch`).
- Redis Software integration suites. PR CI's Test workflow covers the Go and
  Python suites; the analytics workflow covers Terraform.

Review: driverbase stays pinned because its update needs an API and C-bridge
review. No actionable issue found in the scoped diff. Maintainer review is pending.
