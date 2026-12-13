# Verification plan

- Check differing NULL placement on physical input.
- Compare exact SQL results on Redis Software with verified active 4× QPF.
  Use module-grouped arms, a FULL join, a predicate on two prefix extrema,
  and OFFSET spanning multiple partitions.
- Verify that a failing outer predicate after the limit retains its error.
- Benchmark the independent gate on canonical Q51 and inspect rows advanced
  and full-fetch latency on dedicated Arm64.

[Intent](intent.md) · [Specification](spec.md)
