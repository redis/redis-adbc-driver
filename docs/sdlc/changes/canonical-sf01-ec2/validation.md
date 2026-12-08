# Validation and review record

Date: 2026-12-08 America/Los_Angeles. Driver source:
`dd3fbd250505535aef617e840359c76d06d51542`. No driver Go source changes.

- All 134 queries passed on Redis, DuckDB, PostgreSQL and ClickHouse at SF 0.1:
  2,144 independently validated full-fetch outputs; no benchmark skips or failures.
- Fresh postflight RAM/active 4x QPF, workers/routing, primary health and TLS/RESP3
  verification passed on all three hosts. All services exited successfully.
- Three native libraries match measured metadata and the exact canonical module,
  checksums and accepted reader hash; no replacement or dirty native build.
- Historical comparator audited both complete passes, matching SQL, table/result
  counts, and at least one complete reference-result artifact SHA-256 per query.
  It retains all timing increases and actual environment/source drift.
- Harness tests: `python3 -m unittest discover -s benchmarks/olap-release -p 'test_*.py'`:
  193 run, 190 passed, three skipped (23.169s). After the reference-artifact report
  addition, its three focused tests also passed. CI reruns the full suite.
- Bounded SSM upload test succeeds above the single-command limit and refuses
  corruption before extraction. Existing paired-validation behavior is retained;
  standalone audit rejects a missing validation, and historical comparison
  rejects changed SQL or incomplete engine execution.
- All three EC2 instances terminated; owned root volumes and the task-owned
  security group removed. Private inventory and current pricing quote retained.
- Source/document whitespace checks pass. Frozen upstream SQL retains its exact
  original whitespace/line endings, verified by query manifests; it is excluded
  from formatting checks rather than normalized after measurement.
- Publication check scans actual deployment secrets, IDs, key material, JSON,
  local Markdown links, script hashes, source identity, validation and cleanup.

Review passes: lifecycle/resource ownership and bounded upload transport checked;
no driver SQL or storage changes; no result assertion/skip weakened; benchmark
claims distinguish fresh-host historical results from causal evidence and keep
all earlier data frozen. Human maintainer review remains required before merge.
CI status is in the publication PR, not inferred from this record.

See the [study](../../../../benchmarks/olap-release/results/canonical-sf01-ec2-2026-12-08/README.md),
[intent](intent.md), [spec](spec.md) and [plan](plan.md).
