# Specification

See [intent](intent.md) and [plan](plan.md). Status: implemented; review pending.

Keep every existing COMMAND INFO entry, preserving main's positive-semijoin
plan/execution positions (22 and 23, zero based). Append GROUPKEYS at position
25, after join-plan cleanup at position 24. Enable positive semijoin only when both commands are advertised, and enable
filtered membership only when GROUPKEYS is advertised. Missing entries and
truncated replies must disable only the affected capabilities, without panics.
Retain all client capability fields and require advertised join-plan cleanup
independently of membership. No data layout or SQL semantics change.

Acceptance: exercise all sixteen presence combinations of the four commands
across reply lengths 0 through 26 using the name-based probe hook. Existing
capability regressions and the unit-only suite must pass. Live Software/Arrow
execution is not required for this negotiation-only merge resolution; unit
results do not establish Redis Software compatibility or benchmark performance.
