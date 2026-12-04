# Spec

2026-12-03; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Contract

No observable behavior changes. Specifically, nothing changes in:

- SQL results, errors, SQLSTATEs or option names and values;
- storage protocol 17, key layout, Redis Functions inventory or the commands
  sent (one exception: some expression-contains predicates now stop walking
  at the first match, see below);
- exported Go API in the root package, the C ABI in `go/pkg/`, or the CLI.

## What counts as dead

A function is removed only if `deadcode -test` (golang.org/x/tools) reports
it unreachable from every `main` and test of the module, and the module
still vets under every build-tag combination it supports (`driverlib`,
`driverlib,duckdb`, `scanprefetchoff`, `purego`, `CGO_ENABLED=0`,
linux/amd64). `deadcode` does not see cgo `//export` roots, so "reachable only
from tests" results are confirmed by hand against `go/pkg/` and `go/cmd/`
before acting on them. Unused types, fields, constants and never-assigned
function-typed hook variables come from a type-checker pass over the package
together with its in-package tests.

## Changes

- **In-place adoption.** Remove `adopter.run/apply/reserve/commit/adopted`,
  the `checkInPlace` checklist family, `inPlaceTarget`, `adoptHazards`,
  `adoptRecord` and `whyWeaker`. The legacy layout fixture
  (`adoptingKey`, `adoptIndexName`) moves into
  `snapshot_import_legacy_integration_test.go`, which seeds that layout to
  prove rejection. `inplace.go` keeps `ChecklistSQLInPlace` (still the report
  name for managed and unmanaged checklists), `keyStats` and `verb`. Its header
  now describes the key-row layout that live, unmanaged and foreign tables
  share.
- **Other dead functions.** `CommentStmt.name`, `selectPlan.withoutFrom`,
  `itmIn.value`, `closeQuote`, `parser.parseCount`, `probeStarRow`,
  `parallelOwnedStarJoinPages`, `store.snapshotCompactionCurrent`,
  `store.snapshotSchemas`, `store.ensureRegistry`, `store.resumeCleanups`,
  plus unused test helpers (`evalInZone` and several `sqlHarness` methods).
- **Unused state.** `regexpSearch.from` (`at` compiles an ARE instead),
  `joinSpill.dimRows`, `registryMarker`.
- **Never-set test hooks.** `testHookAltered`, `testHookRewriteStep`,
  `testHookRekeyStep` and `testHookTruncating`, with their call sites. No test
  assigns them, and CLAUDE.md asks fixtures not to depend on the legacy
  mutable-ALTER hooks.
- **Test-only wrappers moved to tests.** `mergeSpillRuns`,
  `deferredDimensionProduct`, `parallelStarJoinChunks`,
  `parallelStarJoinPages(Mode)`, `newHashPagePrefetch`,
  `completeSnapshotBudget`, `store.completeFlexOverBudget`,
  `completeSnapshotIDs`, `store.retainSnapshotOperation`,
  `containsTaggedNested`, `unmanagedProjectionRead.batch` and
  `workerBudget.acquire` move unchanged into the test files that use them.
  Comments that cited `completeFlexOverBudget` now cite
  `flexCandidateCounts.refused`.
- **Constant snapshot flag.** `databaseImpl.snapshots` was always `true`, so it
  is removed. `clientConfig` always enables context deadlines;
  `OptionStringStatementSnapshots` still reads `true` and still rejects
  anything else. `openSnapshotCatalog(ctx, enabled, importing...)` becomes
  `openSnapshotCatalog(ctx, allowExternal)`: every caller passed
  `enabled=true`. The post-open `!st.snapshots` recovery block in `Open`
  (registry, cleanup and rekey recovery) is removed, because a successful
  open always sets `st.snapshots`. Reader-only connections never open the
  catalog, so the later `st.snapshots &&` checks stay. The tests that read the
  field now assert the same facts through `clientConfig` and `GetOption`.
- **Retired developer tools.** Delete `go/internal/benchproxy/` and
  `go/clickbench_execution_profile_test.go`. Nothing imports, runs or
  schedules either. CI and release build only Linux and macOS. The mention
  in `docs/partitioned-exact-aggregates.md` now refers to wire measurements
  in general. The historical issue #323 report keeps its reproduction
  commands, plus a note that they need a checkout that still contains the
  test. `benchmarks/clickbench/validate_local_execution.py` (which validates
  that test's output directories) and its unit test stay.
- **Retired SIMD experiment.** Delete `go/internal/intpredicate/` and
  `go/integer_simd_profile_test.go` / `go/integer_simd_prefetch_profile_test.go`
  (its only importers). `golang.org/x/sys` was a direct requirement only
  for that package's CPU detection. `go mod tidy` now lists it as
  indirect, at the same version, with no `go.sum` change. The `purego` build
  tag no longer selects anything. `benchmarks/integer-simd/README.md` and
  `docs/gpu-execution.md` now say the experiment's code was removed. Its
  recorded results and the 296-simd records are unchanged.
- **Consolidation.**
  - New `exprContains(e, pred)` in `eval.go`. `isAggregate`, `hasGrouping`,
    `containsSubquery`, `containsSetseed`, `hasVolatile`, `containsWindow`
    and `containsSRF` call it. `hasSubquery`, a byte-identical copy of
    `containsSubquery`, is removed and its callers use `containsSubquery`.
    `exprContains` visits the same nodes as `walkExpr`
    (`walkExprResolved(…, true)`) but stops at the first match. Every
    predicate is a side-effect-free type or name test, so results are
    unchanged.
  - `foldIdentifier` delegates to the identical `lowerASCII`.
  - `containsRef` is replaced by `slices.Contains`.
  - The public error-detail key `adbc.redis.ingest.acknowledged_rows`
    was spelled out in `ingest.go` and `live_ingest.go` and assembled
    from a literal prefix in `unmanaged_replace.go`. All three now use
    `ingestDetailPrefix` and `ingestDetailAcknowledgedRows`. The key strings
    are unchanged, and tests still assert the documented literals. A scan of
    every package-level constant found no other duplicated string values,
    no option key written as a raw literal, and no two options that set the
    same thing.
  - `GetOperationStatus`, `ResumeOperation` and `AbortOperation` share
    `withOperationCatalog`, which validates the handle, dials and checks the
    catalog. Resume keeps its `snapshotTimeout`.

## Risks

- Unreachable-code analysis depends on build tags; mitigated by vetting
  every supported combination.
- The legacy import and Arrow layout inventory integration tests ran and
  passed on Redis Software. The operation retention tests need a Cluster API
  fixture and were only compiled; see [validation](validation.md).
