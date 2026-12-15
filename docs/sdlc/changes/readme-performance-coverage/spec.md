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


## Revised README scope

The latest user instruction narrows README performance to OLAP (SSB, TPC-DS,
TPC-H) and bulk ingestion, comparing the five paths with explicit evidence gaps.
Move OLTP inserts and point reads, including their coverage rows and actual test
conditions, into `benchmarks/oltp.md` and link it from the README. This supersedes
the original requirement to display OLTP results in the README itself.

Keep the historical table-mode ingestion comparison in its own Markdown report,
linked from bulk ingestion with its original persistence and timing caveats.
