# Redis-style Arrow command migration: plan

Date: 2026-12-16. Status: implementation complete; full default integration run in progress.
See [intent](intent.md) and [spec](spec.md).

1. Check merged module commit ancestry; recover the omitted hash-policy packaging
   fix in a separate module follow-up PR.
2. Update Go commands, capability/error tests, embedded publication functions,
   Search fixtures, Software package readiness and active user documentation.
3. Run gofmt, function generation/inventory checks and unit-only tests.
4. Run make redis-up in an owned Compose project with the current module package;
   verify effective 4x QPF, then run default and relevant Arrow integration suites.
5. Record results and remaining gaps; submit reviewable draft PRs. Human merge
   review remains pending.

Actual results and initial runner corrections are recorded in [validation](validation.md).
