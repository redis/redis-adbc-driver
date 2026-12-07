# Plan

See [intent](intent.md), [spec](spec.md) and [validation](validation.md).

Status: all six steps completed; implementation and paired evidence are in
[PR #873](https://github.com/redis/redis-adbc-driver/pull/873), awaiting maintainer review.

1. Add typed partial states and a lazy pure-numeric expression DAG, retaining
   existing transport and external merge. Add differential/bounds/error tests.
2. Validate on a dedicated local Software fixture with active verified 4x QPF;
   run focused decimal integration, package tests and the Software suite.
3. Reverify company AWS policy privately and provision three tagged dedicated
   EC2 hosts. Run frozen baseline suites and collect immutable artifacts.
4. Capture baseline CPU/allocation/GC profiles on loaded TPC-H Q1. Build the
   changed driver and repeat profiles and all 134 queries on identical fixtures.
5. Independently audit all result validations, metadata, QPF proofs, hashes,
   source identity and regressions. Publish sanitized reports and reusable scripts.
6. Terminate all owned EC2 hosts and remove the owned temporary security group;
   retain receipts privately and submit a reviewable PR without merging it.
