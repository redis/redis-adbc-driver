# Implementation and verification

- Bind indexed correlation columns to their stored join inputs and reuse scalar grouping and result caching.
- Compare the optimized query with the original execution on Redis Software with verified active 4× QPF. The regression covers equal decimal minima, nonmatching regions, NULL costs, and absent groups. Verify one grouped probe serves the outer keys.
- Compare the original and optimized TPC-H Q2 on dedicated Arm64 EC2 at scale factor 0.1 with identical SQL, projections, and full-result validation.

## PR #1012 regression follow-up (2026-12-13)

At source `34e3342b`, the ordinary Go CI shard failed because
`TestSQLFlexCorrelatedJoinKeepsDemandLimit` required per-key runs while the new
joined scalar probe correctly selected batching. The aggregate Linux check
failed as a consequence.

Keep the demand-limit regression on the explicit per-key strategy, preserving
its row, Search union and window-count assertions. Then enable joined scalar
probing on the same fixture and require identical rows, zero per-key runs and
at least one grouped probe. This changes test coverage only; production strategy
selection and its default remain as specified. Albert Wong requested the PR fix
at [PR #1012](https://github.com/redis/redis-adbc-driver/pull/1012).

Local verification: `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1
-p 1 ./...` and `go vet ./...` passed on macOS Arm64. Integration tests without
an endpoint were skipped in the unit pass. The revised demand-limit regression
passed against the dedicated Redis Software 8.8 three-shard TLS fixture, through
`software-setup.sh --exec` after its effective active 4× QPF and persistence
policy gates. This fixture uses the macOS Docker published-port route and forces
the driver's Flex mode; it is not a Flex server or a benchmark rerun.

[Intent](intent.md) · [Specification](spec.md)
