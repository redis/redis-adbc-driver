# Plan

2026-11-29 (base main `88a59736`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. Profile Q78 on the TPC-DS SF1 Flex fixture, and read `ctePushdowns`' outer-join and qualifier rules.
2. Add `cte_pushdown_outer_test.go`: Q78's shape over two grouped WITH queries, and the other cases:
   - qualified references;
   - two NULL-supplying references to one WITH query;
   - no constant;
   - a WHERE on the NULL-supplying side;
   - a non-equality ON;
   - RIGHT JOIN;
   - one WITH query on both sides;
   - an unknown FROM item.

   Each checks the rows of every FROM item's relation, and equal results with and without the pushdown. Run it before the change and record the failures.
3. Implement LEFT JOINs, unqualified columns and implied equalities in `ctePushdowns`.
4. Run the unit-only suite, and fix what it finds: `TestDeferredUnionStructureAndResults`, whose single unqualified reference must stay a deferred view.
5. Run the CTE, subquery and join integration tests on a Software RAM fixture with verified 4x QPF.
6. Run all 99 TPC-DS queries at SF 0.1, and profile Q78 at SF1 on Flex.
