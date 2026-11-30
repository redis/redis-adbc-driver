# Spec

2026-11-30; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Cross dimensions in `planSnowflakeShape`

After the spanning tree is built, an item that no equality edge reaches used to reject the shape ("a cross product, never streamed"). It now hangs off the fact as a cross dimension when all of these hold:
- It is an in-memory relation (`isMem`, as WITH query and derived table results are) of at most `snowflakeCrossRows` (64) rows.
- It has no equality edge with any item.
- No condition that spans items reads it. Its own filters stay its filters.
- The shape has no outer item.

Otherwise the shape is rejected, as before.

A cross dimension has no join columns. Its rows, after its filters, form one bucket under the empty key (`starRowKey` of no columns), and every fact row probes that key and matches each of them:
- **Multiplicity:** as in the eager join, each fact row is repeated once per row of the relation, and no row is kept when the relation has none.
- **Key demand:** a cross dimension contributes none (`starFactDimensionDemand`), and an empty one still proves the join empty.

## Tests

`TestSnowflakeRejectsUnsafeShapes`' cross-product case now joins the 275-row `partsupp`, since a 3-row relation is admitted.

## Not covered

- **Larger cross products,** and cross products with stored tables.
- **Q23's other reads:** after this change it still reads `store_sales` whole more than once, and is flash-bound on the SF1 fixture.
