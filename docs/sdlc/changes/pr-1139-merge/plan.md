# Plan and evidence

Merged main at `3c54e11e` cleanly. Production and test differences from main remain confined to the filtered-tail files. Validation: `env -u REDIS_URI go test -count=1 -p 1 . -run 'TestFilteredTail|TestMergeFilteredTail|TestArrowModule|Test.*BuildBitmap|Test.*JoinedExists'`; `git diff --check`. Redis-dependent cases require a separate verified Software fixture and are not integration evidence here. No benchmarks rerun. See [intent](intent.md) and [spec](spec.md).
