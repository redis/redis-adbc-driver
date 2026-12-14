# Implementation and validation

- Extract the existing build-orientation comparison in
  `go/arrow_segment_table_join.go`, removing its grouped-window restriction.
- Add planner regressions for scalar/grouped aggregates, disabled pruning,
  no filters and LEFT joins.
- Extend the Redis Software running-window fixture with an ordinary scalar
  aggregate over the same selectively filtered date input. Compare fallback
  and module results, then require one module join and a pruned build page.
- Run focused Go checks; run Redis Software integration with verified 4x QPF
  on a dedicated EC2 fixture and record actual results separately.

The old grouped-window-only condition fails the new scalar and grouped planner
cases. Focused and full unit-only Go checks plus `go vet ./...` pass; live database tests require the dedicated
Software fixture and are not established by unit-only integration skips.

See [intent](intent.md) and [specification](spec.md).

Detailed commands and limitations are in [validation](validation.md).

## Synthetic same-fixture timing control

`go/arrow_filtered_build_timing_test.go` is a separate opt-in control that can
be copied unchanged into the baseline checkout. Run only against a dedicated
Redis Software database after verifying active 4x QPF. Set
`REDIS_ARROW_FILTERED_BUILD_TIMING=1` and run
`go test -count=1 -p 1 -v -run '^TestArrowFilteredBuildTiming$' .` from `go/`.
Use `REDIS_ARROW_FILTERED_BUILD_TIMING_SETUP=1` once to create the dedicated
9,600/12,000-row fixture, then unset it and reuse that fixture for both
revisions. `REDIS_ARROW_FILTERED_BUILD_TIMING_LABEL` labels the receipt.
`REDIS_ARROW_FILTERED_BUILD_TIMING_CLEANUP=1` drops those two test tables after
the final pass. All these variables control this test only.

Keep the module binary and endpoint the same for the driver comparison. Each
pass validates fixture row counts outside timing, performs one warmup and
seven timed complete query fetches, and asserts `3591.00` every time. The JSON
receipt includes samples, median, query SHA-256, fixed one-worker profile,
client OS/architecture/Go version and a separately executed plan-metrics
receipt. Baseline fallback is permitted. This synthetic control is distinct
from the actual TPC-H, TPC-DS and SSB queries and proves no full-suite speedup.
