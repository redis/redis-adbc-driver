# Specification

Date: 2026-12-13. Status: implemented.
See [intent](intent.md) and [plan](plan.md).

Resolve the overlapping JSON metrics additions in `go/arrow_hash_scan.go`
by retaining every entry from both branches. Preserve identical ranked
membership and non-NULL prefix rollup counters alongside join cleanup counters.
Keep integer-range and outer-fact fields and benchmark metric collection.
Retain main's independent optional command capability probes and cleanup logic.
Use the shared rollup-state capture name with main's context-aware state merge
and partial-group memo flag. Preserve compact DISTINCT and full-join captures.

Validate the combined tree with focused binder, rollup, capability and cleanup
tests, unit-only packages, vet, formatting and benchmark harness syntax checks.
Integration skips do not establish Redis Software compatibility; historical
benchmark results remain attributed to their measured revisions.
