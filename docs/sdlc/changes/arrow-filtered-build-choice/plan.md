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
