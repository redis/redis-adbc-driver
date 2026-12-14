# Specification

See [intent](intent.md) and [plan](plan.md). Status: implemented; review pending.

Keep every existing COMMAND INFO entry, preserving main's positive-semijoin
plan/execution positions (22 and 23, zero based). Append GROUPKEYS at position
26, after integer-range execution at position 24 and join-plan cleanup at
position 25. Enable positive semijoin only when both commands are advertised, and enable
filtered membership only when GROUPKEYS is advertised. Missing entries and
truncated replies must disable only the affected capabilities, without panics.
Retain all client capability fields and require advertised join-plan cleanup
independently of membership. No data layout or SQL semantics change.

Acceptance: exercise all 32 presence combinations of the five commands
across reply lengths 0 through 27 using the name-based probe hook. Existing
capability regressions and the unit-only suite must pass. Live Software/Arrow
execution is not required for this negotiation-only merge resolution; unit
results do not establish Redis Software compatibility or benchmark performance.
