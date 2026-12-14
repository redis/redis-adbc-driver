# Intent

2026-12-03; base: `main` (`681dcd68`). Requested in a Claude Code session:
"look for refactoring, code consolidation and removing code that isn't used
or not useful anymore." See [spec](spec.md), [plan](plan.md),
[validation](validation.md).

## Problem

The Go driver (`go/`, about 117,000 lines of non-test code in the root
package) carries code that no longer runs:

- The in-place HASH adoption path (`adopter.run` and most of `inplace.go`).
  `AdoptHashes` now only dispatches to a managed copy or an unmanaged
  registration, so the old checklist, reservation and commit steps were
  unreachable.
- Functions, fields, constants and test hooks left behind by earlier
  rewrites, such as legacy mutable ALTER/rekey/TRUNCATE hooks that no test
  sets.
- One-line wrappers in production files that only tests call.
- A database-level `snapshots` flag that is always `true` (the option setter
  rejects anything else), with a dead recovery block behind it.
- Two developer-only tools the project no longer uses and that were the only
  non-test Windows build failure: `internal/benchproxy` (a delaying Redis
  proxy for network attribution) and the opt-in
  `TestClickBenchExecutionProfile` (`clickbench_execution_profile_test.go`).
  Both were removed at the requester's direction.
- The completed integer SIMD experiment (#296, no-go decision):
  `internal/intpredicate` and the opt-in `TestIntegerSIMDProfile`,
  `TestIntegerSIMDPrefetchProfile` and `BenchmarkIntegerBatchConversion`.
  The driver never imported it. Also removed at the requester's direction.
- Small, repeated helpers: eight "does this expression contain X"
  predicates each reimplementing the same walk (two of them byte-identical),
  and a byte-identical ASCII lower-casing pair.

## Desired outcome

Remove code that is unreachable in every supported build, move test-only
helpers into test files, and consolidate exact or structural duplicates,
without changing any driver behavior, storage format, option, error or
public Go API.

## Exclusions

- Exported Go API stays, even where only tests call it in-repo: the root
  package is importable and these functions are documented
  (`OpenNativeReader`, `ResumeLiveHashes`, `GetOperationStatus`,
  `PrepareCopyHashes` and others).
- The store-level `!snapshots` code paths (legacy ALTER, rekey, TRUNCATE with
  name claims, and the released-prefix registry) stay. Live execution and
  hash tools create stores with `snapshots == false` and use the shared
  executor, so these paths are not provably dead. Removing them needs
  Redis-backed evidence.
- No file splitting or renaming of the large files (`sql.go`, `query.go`).
  That would be churn without a behavioral reason.
- Historical SDLC records and evidence JSON are not edited.

## Unresolved decisions

- Whether to retire the store-level non-snapshot paths (see exclusions).
- Whether to remove undocumented exported helpers such as
  `CancelLiveHashEvolution`, which nothing in the repository calls.
