# Plan

2026-11-30 (base main `66d37419`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. On the TPC-DS SF1 Flex fixture, heap-profile Q23, Q72 and Q14 with a local build that writes a Go heap profile every 10 s. Find the plan path that holds the memory.
2. Add `TestSnowflakeSmallCrossRelation`:
   - Q23's shape, a two-row relation and a relation filtered to no rows, each streamed and equal to the eager join's rows;
   - a 65-row relation, which keeps the eager join.

   Run it before the change and record the failure.
3. Admit cross dimensions in `planSnowflakeShape`. Run the join unit tests and fix what they find:
   - the outer-join rejection cases must stay rejected, so cross dimensions are refused with outer items and when a cross condition reads them;
   - the cross-product rejection case moves to a larger relation.
4. Run the unit-only suite, and the join integration tests on a Software RAM fixture with verified 4x QPF.
5. Heap-profile Q23 at SF1 with the change. Run all 99 TPC-DS queries at SF 0.1.
