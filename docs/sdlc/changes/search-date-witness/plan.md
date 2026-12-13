# Validation

1. Run `TestArrowGroupedProjectedExists` on Redis Software RAM with the Arrow module and the grouped witness external fixture enabled. Check duplicate and missing keys, NULL dates on either side, and unchanged counts.
2. Run TPC-H Q4 on the same dedicated EC2 fixture with Search witness enabled and disabled. Use the same outer range path, backend, and Arrow projections.
3. Verify exact result digests, selected witness counters, and wall time for each mode.
