# Integration specification

Date: 2026-12-13. Status: implemented. Sources and request: [intent](intent.md).

Preserve both metric counters and JSON entries. After the ordinary segment join
falls back, try disjoint group branches, then grouped SUM pivot, then the existing
singleton and prepared aggregate paths. Preserve the existing early return on
success or error for each path. Incorporate subsequent main changes intact.

Acceptance: no conflict markers, formatted Go, a clean unit-only package run,
and no unintended differences from main beyond the original PR and these records.
Native Arrow execution requires a separate verified Redis Software 4x QPF fixture;
unit checks do not establish native compatibility. See [plan](plan.md).
