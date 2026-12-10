# Managed point-read stage attribution: intent

Date: 2026-12-09. Requestor: Albert Wong, following a question about whether the driver should add query caching. Author: Claude Code. Source: `780b115d`. Status: diagnostic only; no production change or human maintainer approval inferred.

The driver has no cross-statement result, plan or metadata cache. The candidate in [redis-feature-opportunities.md](../../../redis-feature-opportunities.md) is a bounded cache of immutable table descriptors keyed by physical generation. Before designing it, this change measures how much of a complete managed point read the descriptor lookup chain actually takes, next to the pin, lease, proof and row-read round trips that must stay fresh.

It does not implement, prototype or recommend a cache, change any runtime path, or claim server CPU, Python/ADBC latency or a speedup.

See [specification](spec.md), [plan](plan.md) and [evidence](../../../../benchmarks/point-stage-attribution/README.md).

Review: pending; no PR opened.
