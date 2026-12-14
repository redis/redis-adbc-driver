# Ordered limits and prefix extrema

A small ordered LIMIT over a simple derived SELECT may consume its MIN/MAX
ROWS prefix windows one partition at a time. Hold all pre-window rows first.
Prove one typed partition key, one matching typed window and output order key,
direct projected columns, and a non-failing outer predicate. Preserve source
row order for ties, keep the existing NULL order, and fall back when inner
and outer NULL placement differ and the input contains a NULL order key.

Advance each window before evaluating the outer predicate. Stop only after
enough qualifying rows for both OFFSET and LIMIT. Unsupported shapes and
expressions use the ordinary path. Record the complete input size, the rows
that advanced their prefix window, and the partitions visited.

[Intent](intent.md) · [Verification plan](plan.md)
