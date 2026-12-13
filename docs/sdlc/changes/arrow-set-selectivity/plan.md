# Implementation and validation

Date: 2026-12-12. Source baseline: `3515b34bf`. Status: local validation passed; EC2 validation in progress.
See [intent](intent.md) and [contract](spec.md).

- Add bounded exact-set costing in `go/arrow_plan_cost.go` and integrate it with
  multiway selectivity without applying scalar pair frequencies to a set.
- Retain per-query diagnostics and optional early-membership-probe metrics from
  newer modules, while tolerating older modules.
- Run focused planner regressions, sequential unit-only packages and go vet.
- Run `TestArrowSetCostTiming` on a dedicated Redis Software endpoint with active
  verified 4x QPF, fully fetched validated `513|506` results and ABBAABBA settings.
  The opt-in setup creates 524,289 fact rows and two bounded build relations;
  the fact exceeds the build cap, keeping it as probe across both settings.
- Compare unchanged SSB and TPC-DS SQL on the dedicated EC2 fixtures. Record
  actual source identities, paths and settings. No historical timing is evidence
  for this change. EC2 outcome and cleanup are recorded in the companion module
  report, once complete.

Local `env -u REDIS_URI go test -count=1 -p 1 ./...`, focused set/pair
regressions, `go vet ./...` and `git diff --check` pass. Live tests require an explicit verified
Software fixture and are skipped in the unit-only run.
