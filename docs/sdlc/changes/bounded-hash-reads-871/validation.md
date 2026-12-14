# Validation

Completed 2026-12-07. User requested implementation of #871 and SF 0.1 reruns on
AWS EC2 with Redis Software RAM/verified 4x QPF, independent validation and scripts/results in GitHub.
See [intent](intent.md), [spec](spec.md), [plan](plan.md) and [review](review.md).

## Outcome and source identity

The implementation is available as `adbc.redis.hash_batch_reads=true`, with a
public default of false. Co-located EC2 batching regressed broad reads despite
lower command counts, so it is an opt-in experiment rather than a default
performance recommendation. Snapshot, exact-value and uncertain-reply invariants remain intact.

Native sources were frozen at baseline `b4e1a0884c43898e6949aa885aafa9d7d197cccf`,
enabled `d9ac2c4f90a2f0b0d5482a73490db702855099fe` and final default
`be73beb26eb0e19f6de1fb4c1adab35a9f390b79`. Later changes only add tests,
reporting/support scripts and documentation; production Go sources match the
measured final-default revision. Their native library hashes remain in each
suite's metadata/worker provenance. Test-only follow-ups do not relabel frozen measurements.

## Native benchmarks

Three dedicated m7g.2xlarge hosts, one per suite; all passes reuse identical loaded
fixtures, pinned images/packages and six runtime harness files. Only SF 0.1.
Each of SSB's 13, TPC-H's 22 and TPC-DS's 99 queries passed on Redis, DuckDB,
PostgreSQL ADBC and ClickHouse Arrow in all three passes: **6,432 independently
validated complete outputs**, including one warm-up and three timed runs each.

The [study](../../../../benchmarks/olap-release/results/issue871-sf01-ec2-2026-12-07/README.md)
retains all product timings, every increase, source/executed SQL manifests,
initial/repeat/postflight Software RAM/4x QPF readbacks, worker resource
observations and native library hashes. Validation is a disk-backed full multiset
comparison with duplicate/NULL preservation and relative numeric tolerance 1e-7,
absolute 1e-6. Native validation does not assert result ordering or exact Arrow types.

`paired_report.py` checked source/query/harness/package/resource identity and
all complete-fetch statuses. `audit_ec2_results.py --profiles ...` additionally
checked all 6,432 artifact records, worker exits/OOM counters, affinity 4–7,
8-GiB client cgroups, native-library identity, actual exported SQL bytes and
Software proofs. The initial proof is embedded in baseline `metadata.server`;
repeat passes retain fresh `redis-preflight.json`, and every pass has a fresh
independent postflight. No distribution/settings were relabeled.

## Isolated controls

TPC-H Q1/Q9 and TPC-DS Q4/Q76 used one identical compiled Go test binary across
all eight conditions, explicit false/true and three executions each: 24 separate
profile executions. All six typed multiset digests match per query. SQL hashes
and row counts match the independently validated native corpus.

The [control report](../../../../benchmarks/olap-release/results/issue871-sf01-ec2-2026-12-07/profiles/COMPARISON.md)
retains commands by type, pipeline dispatches, RESP bytes, Go CPU/allocations/GC,
server cgroup CPU and a separate-connection PING probe. Pipeline counts did not
change; server CPU increased in all four pairs. Q76's observed per-run PING p99
increased; the other three decreased. Every percentile/count/error is retained.

Profiles use Go Arrow, CPU/4096-byte allocation sampling and diagnostics/PING,
so they perturb timing. PING includes client scheduling/GC and network time,
drops missed ticks and is not pure server command latency or an SLO load test.
Use unprofiled native C Arrow reports for primary end-to-end timing. Raw pprof
and logs were retained privately before termination, with sanitized symbol-level
reports/metrics in GitHub. No live OSS Cluster API experiment was performed;
same-slot routing is covered by canonical key/declared-key metadata tests.

## Driver and script checks

- `COMPOSE_PROJECT_NAME=... SOFTWARE_SHARDS=3 make -C go test-software`: **passed**, 1,775 top-level passes and 456 opt-in skips, no failures, all packages. `make redis-up` independently verified Software 8.8 RAM/active 4x QPF before testing. The full run included explicit enabled SQL visibility/corruption and enabled semi-join coverage.
- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: passed all packages on the final test sources.
- `go test -race -count=1 -p 1 -run 'TestHashBatch|TestHashFetch|TestRedisFunctionReadOnlyFlags' .`: passed. This also covers the later request-byte/routing test assertions; integration tests need the Software fixture and skip in the pure unit invocation.
- `go vet ./...`, `make -C go build`, `go run ./internal/cmd/genfunctions -check`: passed. The build preserves the Makefile's version linker flag.
- `python -m unittest discover -p 'test_*.py'` in the benchmark directory: **135 tests, 132 passed and 3 skipped optional checks**. Real artifact reports/audits also ran over the completed evidence.
- Fresh Software/QPF readback followed by focused Go tests on the completed SSB EC2 host: binary/NULL/duplicate/exact decimal/reply-budget/wrong-type tests and actual enabled SQL visibility/corruption passed.
- Final JSON, local links, provenance/privacy scan and `git diff --check`: passed before publication. Exported upstream SQL bytes are preserved exactly by a narrowly scoped whitespace attribute; derived report Markdown is normalized without changing numeric data.

Earlier development runs exposed synthetic transport/read-observer assumptions
about top-level HMGET. Fixtures now understand FCALL_RO and count every submitted
physical key, preserving the original no-read/candidate-bound assertions. The
HMGET-specific direct-Nil regression retains the legacy transport; new batch
uncertainty tests reject Nil, wrapped/composed errors, mixed success, late
refusals and unknown outcomes without replay. The final complete Software run
passed after those corrections. The initial profile's diagnostic option was
also corrected to statement scope before collecting the retained controls.

## Cleanup and review

All three owned EC2 instances were verified terminated; the owned temporary
security group was deleted and tagged root-volume inventory was empty. The
local owned Software container and empty Compose network were removed.
[Cleanup receipt](../../../../benchmarks/olap-release/results/issue871-sf01-ec2-2026-12-07/cleanup.json)
records an upper compute estimate of **$1.0934** using the fresh AWS On-Demand
quote ($0.3264/instance-hour); storage, IPv4/network, transfer, credits and billing
adjustments are excluded. Ownership values, policy references, infrastructure IDs,
credentials, Redis Software license files and operational logs stay private.

Agent self-review covered correctness/lifecycle, data ownership/security and
evidence. At the user's request, separate agents reviewed evidence/provenance and
documentation/reproducibility in parallel; no actionable findings remained. Human maintainer review remains outstanding; no merge was performed.

## PR #879 main-branch integration follow-up

Merged `main` at `5a0ec7b8740f151af64b621f938faae722a51593` into the
existing branch without rewriting its measured commits. The two content
conflicts were the database/connection option plumbing: retain both the
opt-in HASH reader and the upstream stage-history/heap-profile diagnostics.
The public HASH-batch default remains `false`. The frozen result directory,
measured source revisions, SQL bytes and settings are unchanged; this merge is
not a new performance measurement.

Conflict-resolution checks: unit-only all-package Go tests, `go vet ./...`,
`make -C go build`, generated function inventory, and the benchmark diagnostics
and isolation unit tests passed (82 Python tests, one optional skip). No live
Redis fixture or benchmark was run for this merge. Review checked option
copy/readback behavior, preserved generated function entries and diagnostics
allowlists, data ownership boundaries, and the unchanged historical evidence.
