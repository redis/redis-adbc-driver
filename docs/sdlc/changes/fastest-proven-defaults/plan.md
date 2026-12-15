# Plan and verification

Date: 2026-12-15. Status: implemented; human review pending.
See [intent](intent.md), [contract](spec.md) and [audit](audit.md).

1. Inspect production gates and existing benchmark controls/results, including
   exclusions and the module capability prerequisites.
2. Replace the 15 remaining measured opt-ins with the existing fastest-context
   policy, threading the context through helpers and private plan reconstruction.
3. Retain standard defaults, explicit overrides and all eligibility/fallback
   proofs. Add real-helper and SQL result/metric checks with empty overrides;
   extend external regressions to cover automatic selection when a module is
   available. Record the complete gate inventory and public profile contract.
4. Run focused and full unit checks, vet, formatting, link/inventory checks and
   focused tests on an isolated verified Software fixture. Do not retime old
   benchmarks or provision external infrastructure.
5. Update the existing draft follow-up PR with the final scope and evidence.

## Evidence

- Full endpoint-free suite passed (`env -u REDIS_URI -u REDIS_SNAPSHOT_URI
  go test -C go -count=1 -p 1 ./...`): root 49.645 s, all other packages passed.
  Redis/module-dependent skips are expected. Subsequent edits extend only tests
  and documentation; their focused results are recorded below.
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go vet -C go ./...` passed on the
  production changes.
- Focused automatic helper, profile override, local predicate pushdown, native
  Decimal grouping/top-K, exact window average, positional ratio, integer-demand,
  shared CTE, bounded dimension and typed triple-key checks passed. They verify
  automatic activation counters/results, standard refusal, explicit opt-out and
  unsupported schema/capability refusal where applicable.
- `make -C go redis-up` passed on a dedicated Redis Software 8.8.0 RAM fixture
  with three shards. `software_qpf_4x` verified active scaling factor 4, six
  effective Search workers, mnp routing and 32 connections before tests.
- Focused `make -C go test-software` passed; V18 live coverage skipped because
  the optional module is not installed. The initial snapshot profile subtests
  skipped without `REDIS_SNAPSHOT_URI`; they were then run separately with that
  variable pointing to the same explicitly disposable fixture.
- The separate `TestSnapshotManagedArrowProfile` run passed both `fastest` and
  `standard` on Software (0.16 s), fully fetching the exact SUM and checking
  stored profile/scan metrics. This native backend check does not establish
  optional Arrow-module compatibility.
- No new Arrow-module integration or performance measurement is claimed. The
  evidence in the audit retains its original sources and server/settings.

Self-review checked every common-policy gate, every remaining raw optimization
switch, all changed helper call sites, profile-context propagation through
planning/replanning and cleanup, and preservation of existing eligibility,
budget, immutable-source, error and fallback checks. This is not human approval.

Final combined-tree verification: the complete endpoint-free suite passed again
(root 49.272 s, all packages passed), as did vet, changed-file formatting,
whitespace, inventory and local audit links. The expanded focused selectors
passed after the last regression additions. The dedicated Software container,
its volumes and network were removed; no fixture resources remain.
