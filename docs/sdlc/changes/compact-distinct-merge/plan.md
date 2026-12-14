# Plan and evidence

1. Merge main and retain both native capture branches.
2. Run the unit-only package suite, formatting and vet checks.
3. Establish a dedicated Redis Software fixture with verified active 4x QPF;
   run focused DISTINCT and HAVING tests, reporting native-module skips.
4. Push the merge repair to the existing PR branch.

The conflict was reproduced by merging `7714c197` into `c78205fa`.
Validation results are recorded below after execution. No benchmark rerun or
performance claim is part of this repair.

[Intent](intent.md) · [Specification](spec.md)

## Integration and validation — 2026-12-13

Main advanced during the repair. Integrated through `9b2f434a`, retaining the
projected UNION implementation and counters, and all native join release
counters in both Go metrics and the benchmark harness. Resolved the subsequent
benchmark metrics-list conflict by retaining both additions.

- Focused `make -C go test-software` selection for
  `TestCompactProjectedDistinctAnti`, `TestProjectedDistinctAntiV9`, and
  `TestCompactItemHavingPreservesDimensionMultiplicity`: passed. The setup
  verified Redis Software 8.8 with three shards, active scaling factor 4,
  six Search workers, mnp routing and 32 connections before execution.
- `TestProjectedDistinctAntiV9` skipped: the local Software fixture lacks
  native Arrow integer table join selectors. This is not native V9 execution
  evidence. The compact DISTINCT waves/raw-budget and HAVING tests passed.
- `cd go && env -u REDIS_URI -u REDIS_SNAPSHOT_URI go vet ./...`: passed.
- Repository Go formatting, `git diff --check`, and benchmark harness Python
  AST parsing passed.
- The dedicated local Software fixture was removed after focused validation.

Review: checked both preserved dispatch branches and their plan/type guards,
and verified that both metrics lists retain unrelated additions. No approval
or new performance validation is claimed.
