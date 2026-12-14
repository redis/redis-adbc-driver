# Specification

Date: 2026-12-14. Source and attribution: [intent](intent.md).
Status: implemented. PR: https://github.com/redis/redis-adbc-driver/pull/1123.

The ratio suite owns its held-memory table fixture and 144 input rows, using
ratio-specific helper names to avoid collisions with ordering experiments.
Preserve the original schema, ordering, limit, NULL and rounding-boundary cases,
result assertions and route counters. Production evaluation is unchanged.

Acceptance: reproduce the undefined-helper build failure before the change;
pass all four ratio tests, the unit-only package suite, formatting and the
workflow's three vet configurations afterward. Redis integration and benchmark
results are outside this test-only correction; historical timings remain tied
to their original revision. See [plan and evidence](plan.md).
