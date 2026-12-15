# Validation

Date: 2026-12-15. Automated agent review; no human approval inferred.

Pulled/pinned driver d586b4c61fad57ddb1ea8ce25f7bfae87f8caf71 and module
8d72f55f7adb5bc136fcf79504f0cbdc1ca7f1c6. Clean measured production sources,
shared library/test binary/module hashes and loaded/package equality recorded.
Module ARM64: 143 unit passes, 8 ignored, locked release/package checks.
Driver ARM64: unit suite and vet passed; 24 targeted Software groups/subtests
passed with verified active 4x QPF. This is not the full integration suite.

144 complete matrix trials: 126 measured, 18 warmups; six extra smoke trials.
Every field validated after every trial, including typed SQL results for ADBC.
All indexes built before timing; verified TLS, AOF always or logged synchronous
PostgreSQL persistence; same CPU/memory/storage limits and separate readiness
clock. Per-trial settings, limits and actual commands retained. No timed retries.
A PostgreSQL pre-matrix launch refused a table left by smoke; cleared only that
owned fixture before any matrix trial began.

Offline audit passed; ten Python tests passed, including rejection of missing
trials, unvalidated values and wrong per-trial QPF. JSON, privacy, local links
and whitespace checks passed. Both EC2 instances, roots and primary interfaces
verified deleted; sanitized cost and cleanup receipts archived. Internal source,
policy, ownership values, operational logs, credentials and licenses stay private.

Review: bounds and no-replay behavior unchanged; no production feature changes.
Actual auto command counts 79/20/17 distinguish API groups from internal writes.
Historical studies retain their original source/settings. One host per engine,
small fixture and seven samples per cell limit generalization; index structures
and transaction semantics differ. No new correctness bug established by this run.
See [full report](../../../../benchmarks/copy-hset/results/2026-12-15-latest/README.md).
