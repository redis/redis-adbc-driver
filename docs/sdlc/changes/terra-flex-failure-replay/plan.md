# Replay plan

1. Replay the mode-dependent tests and native packet boundary on the disposable Terra Flex cluster.
2. Replay the admission and concurrency cases that previously reported redirects or short deadlines. Keep retry, cancellation, and correctness assertions active.
3. Replay remaining candidates in isolated groups, record observed results, and verify a final reset of both primaries.
4. Batch missing-row directory checks before replaying the large managed updates. Use the original row counts and record elapsed times and the exact-absence checks.
5. Record independent Go tests and Go race-detector results. Distinguish new results from the historical full-suite totals.

[Intent](intent.md) · [Specification](spec.md) · [Validation](validation.md)
