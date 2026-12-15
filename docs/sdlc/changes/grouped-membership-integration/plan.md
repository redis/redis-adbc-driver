# Plan and validation

1. Merge main `d639d9fc` into PR head `5d05778b`.
2. Preserve all probes and append V18 after typed HASH and exact DISTINCT.
3. Expand independent capability and truncated-reply regressions.
4. Run focused capability/binder tests, the unit-only suite, vet and diff checks.
5. Push the merge to the existing PR branch without force; leave merge review
   to maintainers.

Validation on 2026-12-15:

- Focused Arrow module capability and native membership predicate tests passed
  (`env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 -run
  'Test(ArrowModule|ArrowNativeGroup|BindArrowNativeGroup)' .` from `go/`).
- All unit-only packages passed with `env -u REDIS_URI -u REDIS_SNAPSHOT_URI
  go test -count=1 -p 1 ./...` (root package 51.470 seconds).
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go vet ./...` passed.
- Changed Go files have clean formatting; `git diff --check origin/main` passed.
  Checking the entire incoming main merge against the old PR parent also reports
  whitespace inside main's historical benchmark patch artifacts; those artifacts
  are preserved unchanged.
- Self-review checked both conflict parents, all capability offsets/prerequisites,
  and the automatically merged metric and client declarations. Human review
  remains pending.

Redis Software/external Arrow integration and benchmarks
are outside this merge-only repair. Unit-suite Redis skips do not establish
server compatibility; the PR's benchmark records retain their measured sources.

See [intent](intent.md) and [spec](spec.md).
