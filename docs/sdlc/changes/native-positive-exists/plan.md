# Validation

1. Test bitmap framing, duplicate outer rows, NULL keys and dates, and the union across separate witness waves.
2. Run the grouped EXISTS fixture with the new module commands enabled. The result and group counts must equal the existing projected witness.
3. Compare both modes on one dedicated loaded SF 0.1 TPC-H fixture with the same projection. Require exact results and a native positive-join receipt before comparing latency.
