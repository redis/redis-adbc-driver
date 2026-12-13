# Verification plan

- Bind the FULL join, join keys and projected fields before exposing its positional view.
- Compare the exact SQL result with the view enabled and disabled on Redis Software with verified active 4× QPF. Check the row receipt and errors from unsupported predicates or projections beyond the limit.
- Exercise padded and duplicate keys, stable order, invalid physical rows and cancellation in the join unit test.
- Measure full-fetch latency and allocations with the view enabled and disabled.

[Intent](intent.md) · [Specification](spec.md)
