# Plan

2026-11-30 (base main `bd31b25a`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. On the TPC-DS SF1 Flex fixture, heap-profile Q14 with a local build that writes a Go heap profile every 10 s, and read the stacks that hold the heap.
2. Read the deferred UNION's admission (`deferredUnionSafe`, `deferredPlanRowBound`), which refuses branches with a WHERE or joins.
3. Add the stream-only view for an aggregate's derived `UNION ALL`: the consumer check, the branch check, `streamUnionRows`, `scanStreamedUnionPages` and the `runView` fallback.
4. Add `TestStreamedUnionAggregate` over in-memory tables, comparing with the materialized rows:
   - streamed: Q14's shape, a consumer WHERE, grouping with HAVING, converted branch types, ORDER BY and LIMIT in the consumer, a failing branch;
   - not streamed: plain branches, which keep the deferred UNION; `UNION` without ALL; a window; a limited branch; an aggregate branch; a non-aggregate consumer.

   Run it with the path disabled and record the failure.
5. Profile Q14 again. The heap still reached 3.5 GB in `cross_items`' `INTERSECT` branches.
6. Run distinct set operation branches through `distinctSetRows`. Add `TestSetOperationBranchesStreamDistinct`: `INTERSECT`, three-way `INTERSECT`, `EXCEPT`, `UNION`, converted types, and the `ALL` forms. Run it with the branch path off and record the failure.
7. Run the unit-only suite; and the union, set operation, CTE, view, aggregate, subquery and Flex integration tests on a Software RAM fixture with verified 4x QPF.
8. Profile Q14 at SF1, and run all 99 TPC-DS queries at SF 0.1.
