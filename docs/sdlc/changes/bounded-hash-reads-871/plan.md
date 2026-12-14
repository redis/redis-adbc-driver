# Plan

See [intent](intent.md) and [spec](spec.md). Status: all six steps completed; see [validation](validation.md).

1. Implement generated read-only function, bounded transport and comparison option.
2. Add transport/error/budget/binary tests and verify normal SQL snapshot behavior
   on Redis Software with active verified 4x QPF. Run package/build/race checks.
3. Run frozen #870 baseline on three owned EC2 hosts, one per SF 0.1 suite.
4. Run changed driver against identical fixtures and all four native engines;
   capture isolated four-query transport controls and server latency probes.
5. Audit independent validations, source/settings hashes and regressions; publish
   sanitized evidence and reusable scripts. Recommend a default from evidence.
6. Terminate owned hosts, delete the temporary security group, verify volume
   cleanup, update README and submit a reviewable PR without merging it.
