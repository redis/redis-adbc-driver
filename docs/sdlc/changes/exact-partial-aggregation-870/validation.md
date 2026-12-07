# Validation

See [intent](intent.md), [spec](spec.md) and [plan](plan.md).

Status: completed 2026-12-07; maintainer review pending in
[PR #873](https://github.com/redis/redis-adbc-driver/pull/873). No merge performed.
Measured driver baseline `4a641e2f6c42399db0e828330508bca47752e2bd`; changed driver
`4a0b6be5a26df2d6371bf9ce88aeb82aa1df62bc`. Later commits add scripts/evidence/docs.

## Redis Software checks

A dedicated three-shard local Redis Software 8.8 fixture was created through
`make -C go redis-up`, with effective active 4x QPF verified before testing.
The full `make -C go test-software` passed across all packages. The root package
ran 2,208 distinct named tests: 1,752 passed and 456 endpoint/profile opt-ins
skipped. This does not claim live Flex or Cluster API coverage. A focused final
pass reverified QPF and exercised current-source decimal, partition/spill,
checked-expression, typed-state and DAG cases; it passed.

Randomized differential checks cover NULL/all-NULL groups, mixed decimal scales,
group/byte flush bounds, repeated groups, MIN/MAX, integer sums, ephemeral input
ownership, overflow, cancellation and visitor errors. Integration compares
exact decimal values/types/scales with serial execution across forced ranges.
The existing high-cardinality multi-spill and deterministic error tests passed.
Unit-only Go tests, focused race tests, `make -C go build` and `go vet ./...`
passed. Unit-only runs skip Redis integration and are not compatibility proof.

## Native EC2 result validation and QPF

Three dedicated AWS EC2 m7g.2xlarge hosts, one suite each, ran both revisions
against identical loaded SF 0.1 fixtures. Both passes validated every complete
result on DuckDB, Redis ADBC, PostgreSQL ADBC and ClickHouse: 13 SSB, 22 TPC-H
and 99 TPC-DS queries, one warm-up and three timed runs, **4,288 outputs** total.
There were no failed/skipped selected queries. No SF 1/SF 10 run occurred.

The paired report independently rejects changes in source/query SHA manifests,
host/server profiles, package/runtime-harness versions, measurement settings
or complete validation. An additional evidence audit checked all 268 query
records, four result-file digests per engine/query, three timed samples,
zero worker OOMs/errors, observed CPUs 4-7/8 GiB, native library identity and
effective Software proofs. Changed-pass preflight timestamps precede query
setup. Independent postflight for all six suite passes verifies RAM, active
4x QPF, six Search workers, mnp/32 connections, noeviction, one active primary,
RESP3 and verified TLS. Full multiset tolerance remains relative 1e-7/absolute
1e-6; output order/exact Arrow physical types are not asserted by that validator.
The existing documented Q78 correction is unchanged.

See [results/method](../../../../benchmarks/olap-release/results/issue870-sf01-ec2-2026-12-07/README.md),
[every paired query](../../../../benchmarks/olap-release/results/issue870-sf01-ec2-2026-12-07/COMPARISON.md)
and [evidence audit](../../../../benchmarks/olap-release/results/issue870-sf01-ec2-2026-12-07/evidence-audit.json).

## Outcomes and profiles

Redis sums of medians, baseline to changed: SSB 3.995168 to 4.004609 seconds;
TPC-H 33.647319 to 30.095790 (10.6% less time); TPC-DS 98.168688 to 98.204792.
SSB/TPC-DS were essentially unchanged. Q1 improved 6.101284 to 3.205585 (1.90x),
warm-up allocations 6.38 to 2.19 GB, and emitted partial states 591,856 to 40
for the same 591,856 represented rows. Commands remained 591,970; no transport
optimization is claimed. All per-query timing increases remain visible.

Paired loaded-Q1 Go CPU/allocation profiles have matching test-source SHA and
typed-result digest. Numeric summaries and stack-only top reports are public;
raw operational profiles/binaries remain private. Profiling is outside native
timing and uses Go Arrow rather than C Arrow. It is one sampled pair, with
GC/server-cgroup counters and scope limits retained, not a statistical study.
The new typed path does not populate the separate partition-fetch timer: its
zero must not be interpreted as zero fetch cost. Baseline ran first on each
host; no randomized-order or larger-scale performance claim is made.

## Saved scripts and artifact checks

The public provision/start/collect/terminate controller was exercised on the
three actual owned hosts. Repeat/profile scripts preserve fixtures, source
provenance, baseline libraries/exports and fresh QPF preflight proofs. An initial
TPC-H repeat setup missed the removed disposable DuckDB extension cache, before
any timed query. The script was fixed and benchmark setup resumed without data
reload. TPC-DS ran the corrected complete repeat script. One overlapping export
was rejected by its transport SHA check; sequential collection then succeeded.
The documented workflow requires sequential same-host export/profile actions.

The final Python harness ran 133 tests: 132 passed, one explicit opt-in cgroup
test skipped. New controller checks cover partial-collection labeling and
digest-mismatch rejection; existing ownership/tagging safeguards passed. Python
syntax, generated remote source compilation, report self-comparison and
changed-source refusal passed. Manifest, relative-link, whitespace and public
privacy audits were completed before publication. Scripts are saved in the
[EC2 instructions](../../../../benchmarks/olap-release/ec2/README.md).

## Cleanup and review

All three EC2 instances were verified terminated, the owned temporary security
group was deleted and no owned root volumes remain. Root delete-on-termination
flags were independently checked. The owned local Software fixture was removed.
Aggregate estimated compute was $0.6852 at the freshly verified $0.3264/hour
on-demand rate, excluding storage/transfer and billing adjustments. Public
[cleanup evidence](../../../../benchmarks/olap-release/results/issue870-sf01-ec2-2026-12-07/cleanup.json)
contains no infrastructure identifiers. Credentials, internal policy references,
license material and operational receipts remain private.

Self-review checked exact arithmetic, lazy expression/error order, typed scratch
ownership, bounded groups/spills, snapshot preservation, cancellation, unchanged
HASH transport/Flex paths, complete-result evidence and private-data exclusion.
Maintainer review is pending; this record does not authorize a merge.
