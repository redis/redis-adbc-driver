# Verification plan

- Compare independent expected rows on verified Redis Software with active 4× QPF. Check both gates and show the complete native group count alongside the smaller arm window count.
- Compare complete and deferred partitions with signed values, NULL keys, differing NULL placement, repeated ordinal access and missing sums.
- Confirm fallback preserves SQL errors from the arm, join and outer predicate.
- Measure full fetch time and allocation with alternating gate settings on larger synthetic joins before attempting the dedicated canonical run.

[Intent](intent.md) · [Specification](spec.md)
