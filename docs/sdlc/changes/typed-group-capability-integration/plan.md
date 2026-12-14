# Integration plan and validation

Date: 2026-12-14. Status: local validation passed; human review pending.
See [intent](intent.md) and [spec](spec.md).

1. Merge main `933183e17` into PR head `bd6ad69c`.
2. Preserve both branches' capability flags and name-based hook cases, append
   V15 after main's probes and retain the mixed-WHERE-prefix regression.
3. Expand the V15 regression to all 16 availability combinations and all 35
   reply lengths, checking the three independent capability flags.
4. Run focused tests, the unit-only suite, vet, formatting and whitespace checks.
5. Push the merge to the existing PR branch without force.

Validation on the combined tree:

- Focused compact full-join, Arrow capability, mixed-WHERE binding and prefix-key
  tests passed (`go test -count=1 -p 1 -run
  'Test(CompactFullJoin|ArrowModule|BindArrowMixedWhere|BindArrowSegmentPrefixKeys|ArrowSegmentPrefixKeys)' .`
  with REDIS_URI unset).
- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...` passed;
  the root package took 53.484 seconds. Redis-dependent skips are expected.
- `cd go && env -u REDIS_URI go vet ./...` passed with no diagnostics.
- Formatting, `git diff --check` and local change-record links passed.
- Local review verified distinct probe offsets and preserved guarded dispatch;
  this is not human approval.

Redis Software and
external Arrow-module tests are outside this merge-only validation; Redis-dependent
unit-suite skips do not establish compatibility. No benchmark was rerun, and
historical Q97 timings retain their original source and environment provenance.
