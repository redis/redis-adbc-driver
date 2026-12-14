# Specification

Date: 2026-12-13. Status: implemented. Source and requestor: [intent](intent.md).

Merge main while retaining `materializedMaxJoinKeys` alongside
`boundedJoinSearchCostProbes` and `boundedJoinSearchCostCountsSkipped` in
`go/arrow_hash_scan.go`. Keep their existing JSON exports. Preserve subsequent
main additions, including the outer fact fixed sums metric. The opt-in guard,
MAX binding checks, bounded key union and final join equality remain unchanged.

Acceptance: no conflict markers, clean formatting, compilation, unit tests and
vet. External Software/Arrow integration and timing evidence from the original
PR remain historical; this merge does not claim a new integration run.

See [plan and evidence](plan.md).
