# Canonical go-redis: SF 0.1 on EC2

Date: 2026-12-08 America/Los_Angeles. Benchmark execution, validation and cleanup
are complete. Publication checks and CI/review state are recorded in the associated
GitHub PR; no maintainer approval or driver merge is inferred here.

All three requested suites ran on AWS EC2: **SSB (13 queries), TPC-H (22), and
TPC-DS (99), SF 0.1 only**, against native DuckDB 2.0.1, Redis ADBC, PostgreSQL
18.7 through ADBC SQL, and ClickHouse 26.11.13.2 through Arrow. All **134 queries
passed on every product**, with one warm-up and three timed complete fetches:
**2,144 independently validated outputs**, zero failed engine/query records.

## Current source and dependency

Driver source: `dd3fbd250505535aef617e840359c76d06d51542`, the merge of
[driver #892](https://github.com/redis/redis-adbc-driver/pull/892).
It requires canonical `github.com/redis/go-redis/v9
v9.24.2-0.20261208160805-fb01e370b508`, containing accepted upstream
[go-redis #4512](https://github.com/redis/go-redis/pull/4512), with **no replacement**.
This is an exact accepted canonical pseudo-version, not a newly tagged release.
The [dependency audit](dependency-audit.json) binds all three compiled Linux
libraries to native benchmark metadata, source revision, module/checksums and
the resolved reader hash. All three libraries have the same SHA-256.

## All four products

Seconds are **sums of per-query medians**, including complete result fetch and
Python materialization. They are not suite wall times or official TPC scores.

| Benchmark | Queries per engine | DuckDB | Redis ADBC | PostgreSQL ADBC | ClickHouse Arrow |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13/13 | 0.0704 | 4.0976 | 0.2812 | 0.2429 |
| TPC-H, SF 0.1 | 22/22 | 0.2040 | 28.5550 | 1.1520 | 0.6266 |
| TPC-DS, SF 0.1 | 99/99 | 1.0996 | 92.0636 | 35.2609 | 4.2496 |

See [all native timings and statuses](current/RESULTS.md),
[summary](current/summary.json), [execution audit](evidence-audit.json) and
[successful service completion](service-completion.json).

## Comparison with the previous run

The comparison uses the previous study's actual experimental candidate
`45c90d9653922968ec2638e6293af791e4172a79`, including its recorded temporary
contribution replacement. That [historical study](../issue888-sf01-ec2-2026-12-07/README.md)
and every original artifact remain unchanged. Positive change means slower.

| Benchmark | Previous Redis | Canonical Redis | Time change |
|---|---:|---:|---:|
| SSB | 4.104272 | 4.097594 | -0.16% |
| TPC-H | 28.665332 | 28.555038 | -0.38% |
| TPC-DS | 91.162339 | 92.063638 | +0.99% |

**Native query performance is essentially flat; no material improvement is
established.** SSB and TPC-H are slightly faster and TPC-DS is about 1% slower.
All other product changes and every query timing increase are retained in
[COMPARISON.md](COMPARISON.md) and [comparison.json](comparison.json).

These are **fresh-host historical comparisons**, not a same-host paired or
randomized study. Three timed samples per query do not establish statistical
significance. The current merged source also contains intervening query/Flex
fixes and a wider upstream client update; this does not isolate the effect of
canonical dependency adoption alone. [source-change-scope.json](source-change-scope.json)
retains changed production Go files and intervening mainline commits.

Saved server image/resource profiles, package versions, six runtime harness
hashes, executed SQL and table counts match the previous run. The environment
differences are the driver revision and 4 KiB more host-reported physical memory
on the new SSB host; TPC-H/TPC-DS host profiles match. Raw DuckDB database file
hashes differ after regeneration. All five SSB generated table files match
byte-for-byte. Across **all 134 queries**, at least one complete native DuckDB
reference result artifact SHA-256 matches between runs. The comparator retains
those matching hashes. This is an artifact equality check, not a new exact
typed cross-engine assertion; native result validation keeps its numeric tolerances.

## Verified environment and method

Three dedicated EC2 m7g.2xlarge ARM64 Ubuntu hosts, one per suite, each with
8 vCPUs and nominal 32 GiB RAM. Servers use CPUs 0-3. The client uses CPUs 4-7,
8 GiB and four workers. Software has a 16 GiB container limit and 4 GiB database;
PostgreSQL and ClickHouse each have an 8 GiB container limit. Servers are resident
and engines run sequentially in fresh client processes. Native DuckDB is embedded;
these are explicit baseline profiles, not equal-cost or optimally tuned products.

Redis is **Software 8.8.0 RAM**, one primary shard, **active verified 4x QPF**,
six Search workers, mnp routing, 32 connections, noeviction, authenticated RESP3
and verified TLS. Tables use managed snapshots; HASH batching stays disabled.
The Linux client shares the Software server's network namespace. No macOS
published-port query route was used. Setup uses `make -C go redis-up`; live
management checks gate timing and fresh postflight readbacks independently
verify settings, active primary, RESP3 and certificate-verified data connections.
Per-suite metadata/environment and `redis-postflight.json` retain the proofs.

Loading, connection setup, dialect export and validation are outside query
timing. Every warm-up and timed execution fully fetches its output and is
validated against a separately executed DuckDB reference as a duplicate-
preserving multiset, including NULLs, relative numeric tolerance 1e-7 and
absolute 1e-6. Ordering and exact Arrow physical types are not asserted. There
are no skipped benchmark queries and no SF 1 or SF 10 suite executions.

## Reproduce, audit and cleanup

[RUNBOOK.md](RUNBOOK.md) contains the replay commands and proof requirements.
The [saved EC2 scripts](../../ec2/README.md) retain pinned images, source generator
commits and package requirements. [scripts.json](scripts.json) records actual
controller/tool hashes. Bootstrap required a saved controller fix: the growing
bundle is now uploaded in bounded SSM chunks, with length/SHA-256 verified before
extraction. Regression tests cover oversized successful transport and corruption
refusal. The historical reporter separately audits both runs and retains drift;
the stricter same-host paired reporter is unchanged.

The initial configuration referenced a security group removed during previous
cleanup; the failed request created no hosts. A new creation-tagged, task-owned
no-ingress group was used for this run. The [cleanup receipt](cleanup.json)
verifies **all three instances terminated, zero owned root volumes remain and
the task-owned security group was deleted**. Network/IAM resources supplied by
the user were preserved. Compute upper estimate: **$0.3653**, using the current AWS
Price List API quote of $0.3264 per host-hour. Storage/network/transfer, credits
and billing adjustments are excluded. Infrastructure IDs, credentials, policy
references, certificates/keys and raw operational logs remain private.

The saved harness test run completed **193 tests: 190 passed, three skipped**.
The subsequent reference-artifact reporting addition passed its three focused
tests; CI reruns the complete suite for the published commit. The
[publication audit](publication-audit.json) checks actual deployment-secret and
infrastructure-ID exclusions, local links, script hashes, native dependency
binding, complete validation counts and cleanup. Driver Go sources are unchanged
from the measured merge. See [change records](../../../../docs/sdlc/changes/canonical-sf01-ec2/intent.md).
