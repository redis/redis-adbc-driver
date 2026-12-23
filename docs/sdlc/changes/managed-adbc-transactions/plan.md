# ADBC transaction implementation plan

1. Wire the ADBC option and connection methods to the managed workspace and
   preserve commit, rollback, and conflict rules across consecutive transactions.
2. Scope the mode to managed table writes and guard statement paths that bypass
   the private workspace. Forward the Python DB-API autocommit setting.
3. Verify atomic visibility, conflict refusal, rollback, mode changes, and
   live/unmanaged refusals using the public ADBC APIs.

See the [request](intent.md) and [specification](spec.md).

## Verification

- The Go ADBC tests verified private staging, atomic commit, rollback,
  conflicts on either table, enabling autocommit, and connection close.
  They also covered mode refusal and blocked live and unmanaged writes
  through a managed transaction.
- Focused tests passed on Redis Software RAM, Flex v2, and Cluster API
  with verified active 4× QPF. RAM and Cluster API ran under the race detector.
- The shared library built. Python DB-API transaction tests and the upstream
  ADBC transaction-toggle test passed against the verified RAM fixture.
- The Go unit suite, vet, Redis function inventory check, and diff checks passed.
- The DuckDB scanner expectations reflect its pinned source. The extension
  integration still needs a run with the pinned DuckDB scanner build.
