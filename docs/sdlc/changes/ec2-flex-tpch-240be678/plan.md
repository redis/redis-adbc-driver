# Plan

2026-12-05 (UTC), base main `240be678`; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. On one host of the fleet, after its own workstream finished, set aside the earlier source, harness, library and logs. Build the Linux ARM64 library from a `git archive` of `240be678` with `make build` and record its SHA-256.
2. Delete the host's earlier database, which had the 20,000-row `lineitem` rewrite, and create a new one on the same fixture container with `go/flex-setup.sh`. Apply and verify the settings and active 4x QPF through the management API.
3. Check the source SHA-256, then load TPC-H SF1 with `run.py tpch --scale-factor 1 --load-only` from `240be678`'s harness. Record each index's `FT.CREATE` time from the shard log for the gate.
4. Poll the compaction gate once a minute, for at most 45 minutes, with no writes. Do not rewrite rows.
5. Verify QPF, run `supervise.py tpch --scale-factor 1 --reuse-loaded`, and verify QPF again.
6. Verify QPF, rerun the queries that timed out with the harness's single-query protocol into one new output directory, and verify QPF again.
7. Retain the records under `benchmarks/olap-release/results/`, with host provenance and no deployment identifiers.
