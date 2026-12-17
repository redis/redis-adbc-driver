# Implementation and verification

See [intent](intent.md) and [spec](spec.md).

Raise the shared option/discovery maximum, add unit boundary and 105-field budget
cases, and update active option documentation and the discovery diagram. Preserve
historical benchmark evidence and the existing Software integration test's
configured 8192-row exercise; update its invalid configuration boundary to 16385.
Run focused unit tests with REDIS_URI unset, then the unit-only package suite.
These checks do not establish Redis Software compatibility or driver throughput;
no Software endpoint is used for this compatibility change. Review remains pending; no release is created.

Verification on 2026-12-16: the new focused option/discovery tests first reproduced
rejection of the 16384 option and metadata, including a 4096-row preference. After
the maximum changed, `env -u REDIS_URI go test -count=1 -p 1 -run
'^TestArrowInsertBatch' .` passed from `go/`. The final
`env -u REDIS_URI go test -count=1 -p 1 ./...` also passed, including the automatic
profile-default negotiation regression. Integration skips with no Redis endpoint
are expected and do not establish Software compatibility. Changed Go files are
gofmt-clean and `git diff --check` passes. No command inventory changed, no
historical benchmarks were rerun, and no performance claim is made.
