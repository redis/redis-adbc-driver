# Plan

Date: 2026-12-08 America/Los_Angeles. Requestor: Albert Wong. Status: implementation and local/EC2 validation complete; review and CI pending.

1. Freeze current main baseline, consult current AWS tagging policy and launch three owned hosts with creation tags and bounded shutdown. Run all four products and capture Q1/Q9/Q4/Q76 baseline profiles.
2. Add a private prebound positional aggregate-input cursor path sharing existing RESP validation and cursor cleanup. Do not change join row maps or decimal accumulation.
3. Differential-test RESP forms, duplicates, malformed/unused fields, cursor recovery, warnings, NULL/default/error ordering, native HASH precedence, ownership, cancellation and retained-buffer bounds. Run focused race, pure Go, vet/build and full Redis Software 4x QPF checks.
4. Freeze/push the changed source; rerun all suites on the same preloaded hosts and collect matching profiles. Audit source/query/harness identity, all outputs, module/library identity, CPU/memory and performance. Compare the prior saved canonical run separately.
5. Save scripts/results, update README, check privacy/links and unchanged historical files, verify termination/volumes/security-group cleanup, open a review PR and follow CI. Human review is required before merge.

See [intent](intent.md) and [spec](spec.md).

See [validation](validation.md) for measured results and checks.
