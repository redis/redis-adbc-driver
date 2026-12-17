# Intent

Date: 2026-12-16. Base: `5b361c6cb`. Status: implemented; unit verification passed.
Requestor: user in the implementation session. Scope: current driver only; no
backports to older driver releases. No review approval is inferred.

Expose module postings-memory and worker-queue settings in execution diagnostics
so operators can interpret the server resource policy observed during source
inserts. Preserve admission, routing, data ownership and non-replay behavior.

See [spec](spec.md), [plan](plan.md), and [validation](validation.md).
