# Work and evidence

1. Reverify current provisioning policy privately; launch two dedicated tagged hosts with encrypted owned roots and automatic termination fallback.
2. Build the previous candidate, load the synthetic fixture outside timing, and collect matched baseline plus CPU/allocation/module diagnostics.
3. Implement profile-supported improvements and focused semantic/lifecycle regressions; build and test on verified Software 4x QPF.
4. Rerun matched exports, validate every typed value, audit source/binary/fixture identity, and update README and report with measured changes and limits.
5. Terminate both hosts, verify root volumes absent, run evidence/privacy/documentation checks and self-review through REVIEW.md.

Status: three two-host campaigns completed, 84 exports independently validated, both candidates measured on unchanged data/module, profiles and supplemental tests collected. Both EC2 instances terminated and their root volumes were verified absent. Final static, evidence, privacy and local-link checks passed. See [intent](intent.md) and [specification](spec.md).

The retained driver changes preserve IPC pages through lookahead, decode numeric binary inputs without temporary strings, and reuse fused compatible output bindings for managed wide streams without byte budgets. The module stays at the previous one-pass candidate. Complete Redis exports improved 19–20% to 2.42–2.44 seconds; allocated bytes fell 45% and allocation count 80%. See the [report and evidence](../../../../benchmarks/wide-transfer/arrow-postgresql/PROFILE.md).

Self-review followed REVIEW.md: checked synchronous ownership transfer and cancellation/error release, immutable snapshot identity/tombstone checks, generic/native fallback, default/NULL/legacy decoder and error-order preservation, byte-budget and timezone handling, unchanged ACL/TLS boundaries, exact full-value validation and binary/source provenance. Focused race/integration/retained-buffer cases passed on both verified Software hosts; opt-in NUL/schema skips were rerun separately after evidence collection and passed. No actionable finding remained. This is agent self-review, not human maintainer approval or merge.
