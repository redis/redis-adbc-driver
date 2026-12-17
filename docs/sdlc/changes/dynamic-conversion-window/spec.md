# Specification

Date: 2026-12-17 UTC. Base: 1b27646b7. Status: implemented; testing.

Eligible typed source ingestion selects a bounded Arrow slice using fresh
ARROW.LIMITS metadata and explicit user preference (fastest auto uses the shard
ceiling up to 16,384). Apply row/value budgets before growing preflight state beyond its established
4,096-row fence (small requests retain that fence for early collision checks);
encoded request byte budgets can split further. Retain typed Arrow buffers.
Reuse that one discovery for the first request in the slice; discover afresh for
every subsequent request and allow both growth and shrinkage. Keep routing,
registration checks, NULL/type validation, collisions, positive acknowledgments
and non-replay on uncertain outcomes intact. A larger preflight window validates
that whole window before writing it; there is no whole-stream rollback.

Standard remains automatically 128 rows, managed publication stays unchanged,
and fallback conversion allocates at most 4,096 generic row images at a time.
No production default module setting or command name changes.

See [intent](intent.md) and [plan](plan.md).
