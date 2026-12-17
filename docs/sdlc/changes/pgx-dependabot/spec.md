# Benchmark dependency requirements

Recorded 2026-12-16 against `4dbdb903`. See the [intent](intent.md) and [verification](plan.md).

Pin `github.com/jackc/pgx/v5` to v5.9.2 in the direct-copy Arrow benchmark module. This is the earliest version that satisfies the three alerts. Two fixes shipped in v5.9.0, and the remaining fix shipped in v5.9.2. [pgx advisories](https://github.com/advisories?query=ecosystem%3Ago+affects%3Agithub.com%2Fjackc%2Fpgx%2Fv5).

Regenerate the module checksums with `go mod tidy`. Accept the change when Go resolves the patched version and the benchmark module builds and passes its existing tests.
