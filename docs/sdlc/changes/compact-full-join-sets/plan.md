# Integration plan and validation

Date: 2026-12-13. Status: local validation passed; human review pending.
See [intent](intent.md) and [spec](spec.md).

1. Merge main `60aa150f` into PR head `4a115f39`.
2. Resolve the native grouped-join dispatch conflict by retaining both capture
   branches, each returning its own handled/error result.
3. Incorporate subsequent compatible main updates through `7714c197`.
4. Run focused capture tests, the unit-only suite, vet and diff whitespace checks.
5. Push the merge to the existing PR branch without force.

Validation on the final combined tree:

- Focused full-join partial/NULL-mask, item-HAVING, disjoint-group,
  projected-UNION and independent capability tests passed.
- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...` passed;
  the root package took 52.517 seconds. Redis-dependent skips are expected.
- `cd go && env -u REDIS_URI go vet ./...` passed with no diagnostics.
- `gofmt -l go/arrow_segment_table_join.go`, `git diff --check` and local
  change-record link checks passed.

The earlier suite overlapped the second merge and vet observed a mixed source
inventory; a clean full run on the final combined tree passed as recorded above.
No Redis Software or external Arrow-module tests have been run for this merge.
No benchmark was rerun; the PR's original measurements retain their provenance.
The local review checked that both capture branches remain independently guarded
and preserve their existing error/fallback behavior; this is not human approval.
