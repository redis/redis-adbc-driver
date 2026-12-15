# Matched COPY versus latest merged Redis inserts — December 15, 2026

Driver: `d586b4c61fad57ddb1ea8ce25f7bfae87f8caf71`. Module: `8d72f55f7adb5bc136fcf79504f0cbdc1ca7f1c6` (0.12.0/native 12).
Both are clean, pulled merged revisions; production source is unpatched.
This campaign reruns both PostgreSQL paths and all four Redis paths.

## Durable acknowledgment

Seven measured repetitions after one warmup for each cell; 10,000 rows ×105
public fields. All 144 trials (126 measured, 18 warmups) passed exact validation.

| Typed insert path | 128-row API batches (s) | 1,000-row API batches (s) | 10,000-row API batch (s) |
|---|---:|---:|---:|
| Redis Arrow ADBC, live, fastest | 3.650 | 2.430 | 2.305 |
| Redis native ADBC, live, fastest | 5.396 | 4.288 | 4.218 |
| Redis pipelined HSET | 9.357 | 9.009 | 8.972 |
| Redis pipelined HSET + MULTI/EXEC | 5.271 | 4.866 | 4.915 |
| PostgreSQL typed text COPY | 2.339 | 2.122 | 2.074 |
| PostgreSQL typed binary COPY | 2.264 | 2.046 | 1.959 |

## Index readiness and independent count

Same start as acknowledgment, extended through Search readiness and independent
count. Exact field validation remains outside both clocks.

| Typed insert path | 128-row API batches (s) | 1,000-row API batches (s) | 10,000-row API batch (s) |
|---|---:|---:|---:|
| Redis Arrow ADBC, live, fastest | 4.369 | 3.143 | 3.013 |
| Redis native ADBC, live, fastest | 5.729 | 4.630 | 4.552 |
| Redis pipelined HSET | 9.360 | 9.012 | 8.975 |
| Redis pipelined HSET + MULTI/EXEC | 5.274 | 4.869 | 4.918 |
| PostgreSQL typed text COPY | 2.343 | 2.126 | 2.078 |
| PostgreSQL typed binary COPY | 2.268 | 2.050 | 1.963 |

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
no swap. On each host, compilers and unit/integration tests finish before its timed matrix. PostgreSQL timing overlapped Redis compilation on the other host.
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


## Automatic batching and actual execution

Arrow requests auto/4096, negotiated against module row/byte/cell budgets.
Measured typed insert command counts by API size: {128: [79], 1000: [20], 10000: [17]}. A 1,000-row API
batch is not a promise of one command or one atomic commit. COPY commits each
API batch. Native ADBC uses bounded transactions/guards. HSET pipelines are
per-row writes; MULTI/EXEC groups execution without rollback semantics.
Command receipts cover acknowledgment and readiness, excluding full validation.

## Sources, checks and limits

See [summary](summary.json), [Redis](redis.json), [PostgreSQL](postgresql.json),
[build proof](build-proof.json), [verification](verification.json) and frozen
[controller sources](sources). Every field is validated through raw Redis HMGET;
ADBC also performs a full typed SQL fetch; PostgreSQL validates every typed row.
Per-trial gates record QPF, persistence and negotiated limits. Both engines use
the same deterministic fixture and client package versions. No uncertain write
is replayed. A setup-only PostgreSQL launch initially refused the table left by
smoke; that fixture was cleared before any matrix insert, with no timed retry.

The ARM64 module passed 143 unit tests, eight ignored, locked release and package
checks. Driver unit suite/vet and 24 targeted Software groups/subtests passed
with verified 4× QPF. This is not a full Software integration-suite run.
No ClickBench/Flex or managed/unmanaged ingestion measurements are claimed.
One host per engine leaves host variation unresolved; seven samples per cell do
not establish production tail latency or saturated capacity.

## Cleanup and cost

See [cleanup](cleanup.json), [cost](cost.json), [price](price.json) and
[resource receipts](resources.json). Both instances, both root volumes and both primary network interfaces were
verified deleted. The compute-only upper-bound estimate is $0.323. Compute estimate excludes EBS/network,
taxes and credits. Operational identifiers, credentials, policy/owner records,
licenses and module implementation source stay private.

## Audit

```sh
python3 benchmarks/copy-hset/latest_report.py benchmarks/copy-hset/results/2026-12-15-latest
```
