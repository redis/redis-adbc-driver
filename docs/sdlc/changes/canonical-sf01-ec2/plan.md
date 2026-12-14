# Execution plan

Date: 2026-12-08 America/Los_Angeles. Requestor: Albert Wong. Status: all benchmarks, validation and cleanup complete; publication CI and maintainer review are tracked in the associated PR.

1. Verify merged source, canonical dependency and current AWS tagging policy.
2. Provision three tagged owned hosts and run the saved EC2 harness. Fix the SSM payload-size bootstrap failure with bounded chunks and verified digest; regression-test both successful transport and corrupted upload refusal.
3. Validate all query results, collect whitelisted artifacts and prove the dependency compiled into each native binary.
4. Compare with the prior experimental candidate, recording fresh-host differences and limits. Save scripts, results, audit and README links.
5. Verify cleanup, check publication contents, open a review PR and follow CI to completion. Human maintainer review remains required before merge.

See [intent](intent.md) and [spec](spec.md).
