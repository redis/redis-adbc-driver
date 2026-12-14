# SF 0.1 EC2 comparison artifacts

See [every query and status](RESULTS.md) and [summary](summary.json).
Review validation counts and failures before claiming completion.

Each query uses one warm-up and three timed complete fetches; source preparation, loading and independent result validation stay outside timing. Validation compares full multisets with duplicates/NULLs preserved and numeric relative tolerance 1e-7, absolute 1e-6; output ordering/exact Arrow types are not asserted.

Per-suite metadata/environment files record actual revisions, resource profiles, versions and Software settings. SQL/source manifests and result-file digests are retained. Native DuckDB is embedded; profiles are not equal-cost comparisons. These are informal query comparisons, not official TPC scores.
