# Integration plan and validation

Date: 2026-12-13. Status: validation in progress; human review pending.
See [intent](intent.md) and [spec](spec.md).

1. Merge main `60aa150f` into PR head `4a115f39`.
2. Resolve the native grouped-join dispatch conflict by retaining both capture
   branches, each returning its own handled/error result.
3. Run focused capture tests, the unit-only suite, vet and diff whitespace checks.
4. Push the merge to the existing PR branch without force.

Validation results will be recorded after the commands complete. No Redis
Software or external Arrow-module tests have been run for this merge.
