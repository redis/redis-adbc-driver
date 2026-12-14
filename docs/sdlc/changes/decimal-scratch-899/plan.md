# Plan for exact decimal scratch (#899)

Date: 2026-12-08 America/Los_Angeles. Requestor: Albert Wong. Baseline: `88e23655`. Status: implementation and local/EC2 validation complete; human review pending.

1. Freeze merged #898 baseline and provision three tagged owned EC2 hosts after current policy verification; run all four products and fresh Q1/Q9/Q4/Q76 profiles.
2. Add bounded per-node exact decimal scratch with immutable owned handoffs and prebound scale constants for eligible arithmetic.
3. Differential-test exact semantics, input/sibling ownership, retention, concurrent workers, spill and cancellation; run pure/race/full Software checks.
4. Freeze source and rerun all 134 SF 0.1 queries on the same fixtures, profiles, fresh memory controls and alternating-order native controls. Validate all results and compare fresh/historical runs.
5. Save public scripts/results and README; audit privacy/links/source, clean up cloud/local resources, open a PR and follow CI. Human review before merge.

See [intent](intent.md), [spec](spec.md).

See [validation](validation.md) for actual evidence.
