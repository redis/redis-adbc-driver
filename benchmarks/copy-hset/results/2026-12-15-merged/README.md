# Matched PostgreSQL COPY versus merged Redis inserts — December 15, 2026

Driver: `dd9b1364fb23b4a295d14a2e02bffd45261c1fc8` (merged #1165, production
code includes #1163/#1164). Arrow module:
`91af36704b257a981a408c501f4b9647f63d3645` (merged #101, package 0.11.0/native 11).
Both repositories were pulled before building; measured source is unpatched.
This is a new comparison with PostgreSQL 18.7, not a relabeling of the earlier
persistence-disabled SQL INSERT/COPY table or the three-feature Redis-only run.

## Durable acknowledgment

Seven measured repetitions per cell after one discarded full-trial warmup.
All values are seconds to insert **10,000 rows × 105 public fields**. Every
stored field is independently validated after each trial. All cells, including
slower controls, are retained.

| Typed insert path | 128-row batches (s) | 1,000-row batches (s) | 10,000-row batch (s) |
|---|---:|---:|---:|
| Redis Arrow ADBC, live, fastest | 3.680 | 2.783 | 2.682 |
| Redis native ADBC, live, fastest | 5.514 | 4.362 | 4.306 |
| Redis pipelined HSET | 9.452 | 9.079 | 9.069 |
| Redis pipelined HSET + MULTI/EXEC | 5.301 | 4.884 | 4.956 |
| PostgreSQL typed text COPY | 2.417 | 2.221 | 2.090 |
| PostgreSQL typed binary COPY | 2.289 | 2.181 | 2.043 |

At 1,000-row API groups, merged Arrow ADBC takes 1.28× the typed binary
COPY elapsed time. Transaction batching improves raw HSET 1.86×; Arrow ADBC
improves on native ADBC 1.57×. These are comparisons of the named clients/APIs
under this fixture, not isolated storage-engine or saturated-capacity results.
The driver is unchanged: eligible typed source transport and native transaction
batching already run automatically in `fastest`; no extra performance flag is used.

## Index visibility and independent count

These clocks start at the **same point** as acknowledgment and extend through
Search readiness plus a separate SQL COUNT for ADBC, an independent Search count
for raw HSET, or a separate PostgreSQL connection's COUNT after commit. They
exclude the later complete field/type validation. SQL counts can have different
execution costs; these are readiness checks, not equivalent query plans.

| Typed insert path | 128-row batches (s) | 1,000-row batches (s) | 10,000-row batch (s) |
|---|---:|---:|---:|
| Redis Arrow ADBC, live, fastest | 4.416 | 3.498 | 3.393 |
| Redis native ADBC, live, fastest | 5.853 | 4.700 | 4.641 |
| Redis pipelined HSET | 9.455 | 9.081 | 9.072 |
| Redis pipelined HSET + MULTI/EXEC | 5.304 | 4.887 | 4.960 |
| PostgreSQL typed text COPY | 2.421 | 2.225 | 2.094 |
| PostgreSQL typed binary COPY | 2.293 | 2.185 | 2.047 |

## Matched fixture and indexing

The deterministic generator is the existing `benchmark.py dataset(10000)`:
49 integer fields (including `id`), 32 strings, 12 dates and 12 microsecond
timestamps. This is 105 fields total, without the historical table-mode fixture's
additional ordinal. PostgreSQL stores those native SQL types; Redis stores exact
native ASCII integer/string representations, dates as epoch days and timestamps
as epoch microseconds. Redis keys are uniquely derived from `id` with a common
hash tag; Arrow input additionally carries `__key`. PostgreSQL uses the same
unique IDs. No NULLs, duplicates or concurrent writers occur in this throughput
fixture; the APIs' collision/atomicity semantics are not made equivalent.

Every trial builds all indexes **before timing**. PostgreSQL has a primary key
on `id` plus 104 valid/ready B-trees, on logged tables. Redis has its key dictionary
plus Search NUMERIC/TAG coverage on every public field. The controller verifies
all attribute types; driver-created live registrations and raw HSET use the
same public-field coverage. Search indexing and B-trees have different physical
structures, token/collation behavior and uniqueness rules. They provide comparable
lookup coverage for this generated data, not identical implementation costs.
No index construction is deferred beyond the clock.

Raw HSET uses redis-py + hiredis with client conversion inside timing. Its pipeline
control disables transactions; the MULTI/EXEC control uses one transaction per
API group. PostgreSQL uses psycopg typed `write_row` with text COPY or explicit
binary field OIDs; row serialization and COPY control/commit traffic are timed.
Arrow/native ADBC receive the same prebuilt, bound typed Arrow inputs through
the Go shared driver and Python ADBC manager. Driver conversion, framing, guards,
submission and reply handling are timed. The input representations and language
boundaries differ by API; this measures their real cost.

## Durability, transport and hardware

Two fresh task-exclusive `m7g.2xlarge` ARM64 instances, one engine per host,
EC2 default/shared tenancy (not EC2 Dedicated Hosts). Matching encrypted 100-GiB
gp3 roots, 3,000 IOPS / 125 MiB/s, same AMI and instance class. Server containers
use CPUs 0–3 and 16 GiB, no swap; single timed clients use CPUs 4–7 and 4 GiB,
no swap. Compilers and unit/integration tests finish before the timed matrix.
One host per engine leaves possible host variation; this is not a crossed-host
replicate. Actual image digests and resource limits are archived.

Both clients use **CA- and hostname-verified TLS**, `localhost` TCP through Docker
published ports on Linux. Connection/authentication and statement binding are
outside timing; each writer persists across all its API groups in a trial.
ADBC clients close after their trial, outside timing, so idle driver background
work does not contaminate raw controls. Both engines are local and unreplicated.

Redis Software RAM uses one primary, noeviction, a 4-GiB database, **active
verified 4× QPF**, six Search workers and `mnp`/32 connections. Setup uses
`make -C go redis-up`. The API and primary's actual `appendonly=yes` /
`appendfsync=always` are verified before/after the matrix **and every trial**.
PostgreSQL uses logged tables, `fsync=on`, `full_page_writes=on`,
`synchronous_commit=on`, `shared_buffers=1GB`, a 4-GiB WAL target and 15-minute
checkpoint timeout. Settings and TLS are verified before/after every trial.
Matching container limits do not make engine buffer/cache policies identical;
this small fixture fits both. Durable acknowledgment here means the verified
local persistence policies; no replica/failover or crash-recovery experiment is
claimed in this rerun.

COPY commits once per API group. HSET alone is atomic per row; MULTI/EXEC groups
execution without rollback semantics. Arrow ADBC remains bounded to 128 rows /
1 MiB per source command: 79 commands for 128/10,000-row API groups and 80 for
ten 1,000-row groups. Native ADBC also has bounded data transactions plus guard/
outcome work. API grouping therefore does not imply identical physical commit
counts; the 128-row cases reduce this granularity difference. Per-trial command
receipts expose the actual paths and transaction counts. Their window includes
acknowledgment and readiness, excluding later full validation; guard/outcome,
background and readiness traffic can appear alongside the insert commands.

## Clocks, validation and complete evidence

Typed input generation and Arrow binding happen before the clock. Timed scope
runs from the first typed insertion call through the final durable acknowledgment,
including client encoding, conversion, submission and replies. DDL, fixture reset,
registration, index construction, connections, imports and exact independent
validation are excluded consistently. No uncertain mutation is retried.
Readiness has its own cumulative clock as described above. The driver’s SQL count
may scan source values; its cost belongs in readiness, not acknowledgment.

There are **144 matrix trials: 126 measured and 18 discarded warmups** across
six API paths and three API group sizes (128/1,000/10,000). Path/group order is
deterministically shuffled within each repetition on each engine. Every cell has
seven measured samples. All trials must complete and pass exact validation;
min/max values and all samples remain in [summary.json](summary.json),
[Redis journal](redis.json) and [PostgreSQL journal](postgresql.json).
Seven samples are a small experiment, not production latency guarantees.
These are fresh synthetic inserts, not ClickBench, Flex or managed snapshot
publication benchmarks. Live ADBC writes application HASHes and a driver-owned
index; managed/unmanaged table modes are outside this comparison.

Redis validation independently reads every HASH field with raw HMGET; ADBC
trials also fetch and compare every typed SQL field, including dates/timestamps.
PostgreSQL validation fetches every typed row. Native command receipts prove
`ARROW.HINSERT.TYPED.IF` for Arrow ADBC and MULTI/EXEC for native ADBC; final raw
controls contain no unrelated driver FCALLs. Loaded/package DSO SHA-256 equality
and clean pulled source manifests are in [build proof](build-proof.json).
Private module implementation source remains in its internal repository.

The merged driver passed its unit suite and `go vet ./...`. The native ARM64
module passed 139 tests (8 ignored), locked release compilation and package checks.
Twenty targeted Software groups/subtests passed under verified active 4× QPF;
these include exact typed buffers, guards, native ACLs, partial acknowledgments,
visibility/fallback, cancellation and overflow. These checks do not claim a run
of the entire Software integration suite. See [verification](verification.json).

Final smoke checks cover all six paths; earlier smoke sources/results and the
preflight CA/isolation corrections are retained separately. None enter matrix
medians. See [preflight notes](preflight-notes.json). The certificate failure
occurred before insertion; the fix uses the explicit driver CA option and never
disables verification. An initial smoke showed idle driver FCALL background work
in raw controls; final isolation closes ADBC clients outside their own trials.

Reproduce the local audit with standard-library Python:

```sh
python3 benchmarks/copy-hset/merged_report.py \
  benchmarks/copy-hset/results/2026-12-15-merged
```

The frozen [controller and generator](sources) require externally verified,
exclusively owned fixtures and private configuration. The controller clears
whole Redis data/indexes and replaces its PostgreSQL table. Never run it on
shared targets. Before provisioning, validate the current company policy and
apply required creation tags to instances/volumes/interfaces. Private policy,
owner values, credentials, AWS identifiers, license files and operational logs
are excluded. Prior results retain their original settings and source labels.

## Cleanup and compute estimate

Both instances terminated; **both root volumes and both primary network
interfaces were verified deleted**. Existing shared infrastructure was unchanged.
See [cleanup receipt](cleanup.json). Aggregate launch-to-verified-cleanup time is
1.244 instance-hours. The AWS Price List API returned
$0.3264/instance-hour, giving a conservative compute-only estimate of
**$0.406**. It excludes EBS, data transfer, tax and credits and is not an
invoice. See [price lookup](price.json) and [cost estimate](cost.json).
