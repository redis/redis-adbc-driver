# Compact grouped decimal prefix sums

The two-table Arrow aggregate can use a compact client merge for one direct
fixed decimal SUM grouped by an integer and date. Its only window must be a
ROWS running SUM of that aggregate over the integer partition and date order.
Output may forward the two keys and window result.

Bind the existing Arrow partial schema and preserve first group observation
order and NULL grouping keys. Merge fixed-width signed coefficients, widening
once to a big integer when signed 128-bit addition overflows. Compute every
prefix and retain exact output decimal scale, including empty prefixes.
Unsupported plans and module limits use the existing path.

[Intent](intent.md) · [Verification plan](plan.md)
