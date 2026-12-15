# Implementation and verification

1. Verify current company policy privately and provision two owned dedicated EC2 instances with creation-time tags, encrypted delete-on-termination roots and a bounded shutdown fallback.
2. Reuse the exact deterministic generator and existing Redis Software setup. Build the pinned module/driver on each host; run PostgreSQL and Redis on the same host for matched pairs.
3. Run one warmup and six alternating measured exports per engine per host. Require full typed value equality and Arrow transport metrics.
4. Audit complete evidence, record per-host medians and variation, and update the root README with a separate dated matched comparison and methodology link.
5. Verify termination and disappearance of owned storage; retain a sanitized cleanup receipt. Run harness syntax, evidence and documentation-link checks and review the diff.

Status: all five campaigns completed, full exports validated, evidence audited, README updated, and both hosts terminated with owned storage absent. See [intent](intent.md) and [specification](spec.md).

Self-review followed all three REVIEW.md passes: verified typed/multiplicity equality, synchronous cursor/string lifetime and missing-slot fallback; native authorization before HASH access and private operational artifacts; exact source/binary hashes and matched clocks. No actionable finding remained in the final change. This is agent self-review, not maintainer approval or merge. Scope limits and rejected experiments are recorded in the [report](../../../../benchmarks/wide-transfer/arrow-postgresql/README.md).
