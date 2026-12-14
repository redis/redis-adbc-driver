# Implementation and validation

Date: 2026-12-12. Source baseline: `3515b34bf`. Status: local and dedicated EC2 validation passed.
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

## Validation receipts and performance scope

The measured driver runtime is `3a7cbf320faca8c29ed4557a798858754d305f54`.
Local sequential unit-only packages, focused set/pair regressions, `go vet ./...`
and formatting/diff checks pass. Unit-only integration skips do not establish
Software compatibility; dedicated EC2 results supply live validation separately.

The dedicated EC2 SSB 3.3 driver-flag control retains both off medians
(10.305 and 10.839 ms) and on medians (10.978 and 11.416 ms): enabling set
costing increases this control's latency by approximately 5.91%. This is a
same-fixture control, distinct from the descriptive baseline/candidate query
comparison. The accompanying module's isolated native executor improvements do
not establish a whole-query gain. The original workload collector whitelists
metrics and omits the newly added early-probe counter; absence in those records
must not be interpreted as zero early probes. Dedicated synthetic receipts
capture the additional metric separately.

The synthetic control uses eight ABBAABBA cases per profile, each with one
warm-up and seven fully fetched timings. Every result is independently checked
against the fixture-derived `513|506` result, and each case asserts the selected
order: off `[f,b,a]`, on `[f,a,b]`.

| Profile | Off median of case medians | On median of case medians | Speedup |
| --- | ---: | ---: | ---: |
| Default features | 6.4403 ms | 3.5244 ms | 1.8273× |
| Isolated ordering path | 38.7883 ms | 22.8326 ms | 1.6988× |

In the default control the existing range-pruning machinery benefits from the
new order, reducing probe pages from 65 to one; both settings execute 513 early
membership checks. The isolated control disables pruning, indexed probing,
lookup memoization, parallel join work and the module's adaptive membership
ordering, keeping 65 probe pages under both settings. Execution early probes
fall from 1,048,578 to 524,802. The two controls distinguish whole-path benefits
from reduced membership work; they are synthetic controls, not whole-suite
speedups. Workload SSB 3.3 establishes no benefit, and its saved collector does
not retain relation-order plan diagnostics.

The [dedicated EC2 report](https://github.com/Redislabs-Solution-Architects/apachearrow-module/blob/bb82f40f9e22c85589418f000944886cdd6981c4/docs/performance/results/selectivity-ec2-2026-12-12/REPORT.md) retains the
[raw synthetic receipts](https://github.com/Redislabs-Solution-Architects/apachearrow-module/blob/bb82f40f9e22c85589418f000944886cdd6981c4/docs/performance/results/selectivity-ec2-2026-12-12/controls/tpcds/driver-timing.json), source
identities, workload controls and verified cleanup receipts. Across the study,
24 workload records and 12 original-SQL controls account for 576 recorded
full-fetch engine validations. Both task instances, root volumes and network
interfaces were removed and deletion verified. The measured driver runtime
remains pinned above; these later documentation updates do not relabel benchmark
sources.
