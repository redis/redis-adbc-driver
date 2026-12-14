# Plan and evidence

Merged main without rewriting history. Combined metrics, program fields, capability probes and prepare paths; updated binder and its regression call. Passed `env -u REDIS_URI go test -count=1 -p 1 . -run 'TestArrowModule|Test.*BuildBitmap|Test.*JoinedExists|Test.*MixedWhere|Test.*TypedGroup'` and `git diff --check`. Redis integration and benchmarks were not rerun. See [intent](intent.md) and [spec](spec.md).
