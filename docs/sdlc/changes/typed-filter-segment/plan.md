# Work and verification

1. Freeze merged baselines and verify current policy privately before provision.
2. Implement additive module commands and independent driver capability probes.
3. Validate mixed typed filters and covered segment reads against HASH results,
   including NULL, exact integers, duplicates, unsupported cases and lifecycle.
4. Run Software race/protocol checks with active verified 4x QPF; repeat the
   unchanged matched benchmark on two dedicated hosts, audit full values.
5. Preserve measurements and private operational artifacts, remove owned
   instances/storage, update README/reports and open linked follow-up draft PRs.

Status: implemented and validated after pulling and merging driver main 05ba0ebc
and module main 91af367. Final measured driver c9c3ad1c/module c1717cc passed
selected Software race/vet/protocol/ACL checks on both dedicated hosts. All 112
wide exports and 56 secondary reads validated exact typed values and required
ordering. Covered ordered segment output is about 17.7× faster with zero HASH
reads; typed filters improve the tested query 0.9–1.4%. Full wide export remains
on HASHes (2.258/2.276 s vs PostgreSQL 1.330/1.342 s). Self-review follows REVIEW.md;
this is not human approval. Both instances/root volumes/owned interfaces are
verified removed; private execution logs are archived. See [full evidence](../../../../benchmarks/wide-transfer/arrow-postgresql/SEGMENTS.md).

See [intent](intent.md) and [spec](spec.md).
