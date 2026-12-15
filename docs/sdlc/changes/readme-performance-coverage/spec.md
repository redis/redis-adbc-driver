# Specification

Date: 2026-12-15. See [intent](intent.md) and [plan](plan.md).

Maintain a workload-by-path coverage matrix. Mark absent evidence as not measured.
Keep individual OLTP inserts separate from bulk append/COPY. Preserve numerical
results, actual table modes, source pins, durability, transport and timing limits.
Supplementary wide exports and operator diagnostics cannot stand in for SQL suites.
Record this persistent requirement in the repository instructions.

Keep supplementary exports and operator diagnostics in a separate Markdown report,
linked from the README, with working relative evidence links.

Keep the larger Arrow batch study and its configuration/latency tradeoffs in a
separate Markdown report linked from the bulk-ingestion section.
