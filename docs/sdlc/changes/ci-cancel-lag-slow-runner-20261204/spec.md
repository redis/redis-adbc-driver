# Specification

2026-12-04. Base: `42ef6b47`. Status: diagnosed; no code change.
See [intent](intent.md) and [plan and evidence](plan.md).

[`TestSQLCancel`](../../../../go/cancel_integration_test.go) keeps its contract:
each statement cancelled 100 ms into its work fails with CANCELLED (SQLSTATE
57014) within `cancelLag` (1 s) of the cancel. The measured lag covers the
whole `ExecuteQuery`/`ExecuteUpdate` call, so it includes statement cleanup
after the executor returns, not only the in-memory row loops.

Classify a failure of this bound as an environment fault only when all of
these hold:

- The same job's other timing-sensitive tests are slower than its sibling jobs
  by a similar factor.
- The job's test step is an outlier among the run's other shard jobs.
- A re-run of the same commit passes with the subtest near its normal 0.10 s.

Otherwise treat it as a regression. Before changing code, capture where the lag
goes inside the statement layer (snapshot pin release, transport finish), not
only in the executor. Do not raise `cancelLag` or skip the subtest to clear a
failure.

Acceptance: the failing and passing logs, sibling durations and the re-run
result are recorded in the plan with their run and job IDs.
