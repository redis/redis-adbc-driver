# Plan

See [intent](intent.md) and [contract](spec.md).

1. Pull both repos, preserve prior evidence, branch changes. Complete. Base driver
   5eeac38dbd4ca065862848dd312ca256e3a911ff; module main advanced to 1120c4f.
2. Implement configuration, bounded negotiation and compatibility. Complete.
3. Add unit/protocol/Software tests for large requests and failure/ACL boundaries. Complete.
4. Verify valid company policy declaration, provision tagged exclusive hosts,
   prepare Software using redis-up with verified active 4× QPF. Provisioned;
   preparation complete. Policy timestamp unchanged, under 24 hours at creation.
5. Freeze/build sources and run two-host matched throughput/latency sweep. Complete.
6. Choose admissible fastest defaults, rebuild, test and benchmark automatic mode. Complete.
7. Publish audited results and README; terminate/verify all owned resources. Complete.

Selected default: 4,096 rows in fastest and the module; standard/old-module
fallbacks retain 128. Final confirmation passes the declared latency bounds.
All 288 matrix trials validate exactly; eight smoke trials are separate.
Go unit/vet, module locked tests (142 passed/8 ignored), package checks and
24 targeted Software groups/subtests on each final host pass. The module's
actual 8,192-row request and 8,193-row rejection are tested on Software.
See [results](../../../../benchmarks/insert-batches/results/2026-12-15/README.md)
and [validation](validation.md). Both instances, roots and primary interfaces
are verified deleted. Internal module overlays remain in its companion repo.

Before PR submission, the user requested a performance-section rewrite. The README
now groups current batching, dated COPY/SQL INSERT comparisons, point reads, wide
exports, operator diagnostics and SQL suites by workload. Historical table values
and source/timing labels remain preserved; earlier append cells stay in their
linked full report.
