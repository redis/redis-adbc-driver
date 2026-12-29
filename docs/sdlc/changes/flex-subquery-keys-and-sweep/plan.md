# Implementation and verification

1. Run the probe matrix against merged main and retain a row and aggregate
   repro for each observed predicate difference.
2. Reuse materialized uncorrelated membership rows in the explicit key planner.
   Check cache, type, scope and batch limits.
3. Add a one-command baseline comparison and an option to sweep the pgdiff
   corpus on both Redis backends.
4. Run the focused and broad sweeps and document remaining differences and
   coverage. File a Jira issue for a previously untracked server defect.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).
