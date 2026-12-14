# Plan

2026-12-04 (base main `240be678`); see [intent](intent.md), [spec](spec.md),
[validation](validation.md).

1. Capture the defect as integration tests before the fix
   (`go/numeric_fallback_scale_integration_test.go`): exact values of
   `ARRAY`, `ROW` and `array_agg` elements and live partition columns built
   from `v / 3.0` and `1.0 / 4`, with `ExecuteSchema` equal to the executed
   schema; refusals for `1.0 / 3`, `ROW(1.0 / 3)`, a 75-integer-digit element
   and a 36-fractional-digit live partition column; controls for the
   top-level column, a `CAST` workaround and retained partitions.
2. Run them on a verified Redis Software 4x QPF fixture against main to show
   they fail there.
3. Rescale in `appendValue` (`arrowDecimal`, `go/arrowconv.go`), with unit
   tests (`go/numeric_fallback_scale_test.go`) that need no Redis.
4. Document the nested and live-partition types in
   [the driver reference](../../../driver-reference.md#supported-sql) and
   [partitioned reads](../../../partitioned-reads.md), and link this record
   from the #823/#824 limitation.
5. Validate: the new tests, the complete ordinary root-package suite on the
   same fixture, the unit-only pass, `gofmt`, `go vet` and the docs check.
6. Open a PR for review; don't merge it. Ask before filing a GitHub issue.
