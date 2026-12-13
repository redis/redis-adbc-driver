# Plan and validation

Date: 2026-12-13. Source: `95a677df1360486f5b05c01ce6e820c16b7776c5`.
Status: local validation passed. See [intent](intent.md) and [specification](spec.md).

1. Reproduce `TestLocalJoinQ19PartDisjunction` before the fix: failed locally,
   matching the PR's Software ordinary shard 1 failure.
2. Prefer the existing disjunction builder for marked local predicates in
   `go/query.go`; extend the regression with an unindexed-size fallback check.
3. Run the unit suite and focused SQL integration fixture on dedicated Redis
   Software after the setup script verifies active 4x QPF.

Results:

- `env -u REDIS_URI go test -C go -count=1 -p 1 ./...`: passed. Tests requiring
  external endpoints/capabilities skip; this is a unit-only pass.
- Focused Q19 planner, integer-set binder and independent module-capability
  regression tests: passed.
- `make -C go test-software TEST_ARGS='-run TestSQLJoinCommonQ19'`: passed on a
  dedicated local Docker Redis Software 8.8.0 fixture with three shards and
  verified active 4x QPF (six Search workers, mnp routing, 32 connections).
  Both toggle values returned exactly `430.0000`. Client: macOS arm64, Docker
  published localhost TLS endpoint. Fixture removed after validation.
- `gofmt` on changed Go files and `git diff --check`: passed.

No benchmark rerun. The optional V9 native-module integration test requires a
separate Arrow-module fixture and is outside this planner-order fix.
