# Intent

Date: 2026-12-14. Requestor: repository user. Baseline: `3538ccb4`.
Status: implemented and verified; not released.

Use MULTI/EXEC where it improves the driver's batch insert path and compare it
against the current implementation. Preserve source ownership, collision checks,
input lifetime, bounded work, acknowledged-row diagnostics and uncertain-outcome
handling. See [contract](spec.md) and [plan/evidence](plan.md).

Managed publication and packed module writes already batch mutations on the
server. Target the per-row native source writer shared by live/unmanaged Arrow
append and unmanaged INSERT. Do not wrap managed publication or introduce a
multi-statement transaction API.

User policy: every feature that makes queries faster in a benchmark automatically
belongs in the fastest profile. This feature follows the existing default
`fastest` profile; `standard` retains ordinary pipelines. The rule is recorded
in root AGENTS.md and CLAUDE.md.
