# Work and verification

1. Verify current policy privately, provision owned tagged hosts with automatic termination, pin clean baseline module and rebased driver snapshots.
2. Run the unchanged matched baseline; implement streamed field extraction and optional typed scalar export with binary compatibility fallbacks.
3. Validate module protocol, duplicates/binary/NULL/expiry/ACL/budgets and driver malformed-IPC/capability/ownership/error behavior; run Software race/integration checks.
4. Run matched candidate and same-binary binary-export control; audit full values, source/binary/fixture and timing boundaries. Profile outside timing.
5. Collect private raw diagnostics, verify teardown/storage removal, update public evidence/README, review and create linked draft module and driver PRs.

Status: complete. Two dedicated Software hosts passed selected race/vet, protocol,
ACL and full-value benchmark validation. Five campaigns (including the rejected
prototype and same-binary controls) validated 140 exports. Final elapsed time is
2.325/2.329 s vs fresh baseline 2.424/2.413 s and PostgreSQL 1.346/1.347 s.
See [final evidence](../../../../benchmarks/wide-transfer/arrow-postgresql/TYPED.md).
Self-review followed REVIEW.md; human maintainer approval remains a merge step.

See [intent](intent.md) and [specification](spec.md).
