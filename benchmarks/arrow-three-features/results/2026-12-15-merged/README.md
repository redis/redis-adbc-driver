# Merged driver and Arrow module — December 15, 2026

Exact pulled heads: driver `05ba0ebcb2ce46d914dff59d658ded866a0ddf34`
(includes merged #1163 and #1164), module
`91af36704b257a981a408c501f4b9647f63d3645` (includes merged #101,
package 0.11.0/native version 11). Both were built without source overlays.
The user's second `git pull` advanced the driver before timing; it was rebuilt
on both hosts. All measured feature paths are selected automatically by `fastest`.
No production implementation or profile changes were needed in this rerun.

## Full-stack comparison and second-host replicate

Medians of seven measured repetitions per cell, after one discarded full-trial
warmup. A speedup divides the original-stack median by the merged-stack median
on **the same host A**. Host B independently repeats the merged stack. Columns
means selected columns for projections/top-K and inserted data fields for append
(the explicit source key is additional).

| Workload | Rows | Columns | Original stack A (ms) | Merged A (ms) | Merged B (ms) | A speedup |
|---|---:|---:|---:|---:|---:|---:|
| Filtered derived top-K | 8,192 | 1 | 55.838 | 10.419 | 9.754 | 5.359× |
| Filtered derived top-K | 100,000 | 1 | 567.794 | 28.901 | 28.520 | 19.646× |
| Typed live append | 10,000 | 3 | 394.489 | 383.879 | 371.803 | 1.028× |
| Typed live append | 10,000 | 105 | 3204.143 | 2951.640 | 2922.399 | 1.086× |
| Managed projection | 2,048 | 3 | 19.123 | 19.058 | 18.066 | 1.003× |
| Managed projection | 2,048 | 13 | 28.938 | 29.514 | 28.685 | 0.980× |
| Managed projection | 2,048 | 32 | 51.253 | 52.825 | 50.815 | 0.970× |
| Managed projection | 2,048 | 64 | 85.363 | 56.436 | 55.025 | 1.513× |
| Managed projection | 2,048 | 105 | 156.660 | 72.129 | 69.829 | 2.172× |

The dense 64/105-column projections improve **1.51–2.17×**, filtered top-K
**5.36–19.65×**, and source append **1.03–1.09×** on host A. Sparse projections
retain the existing API: 3 columns are effectively unchanged, while 13 and 32
columns are **2.0% and 3.1% slower** than the original-stack reference. These
controls remain visible; this is not a general acceleration claim for sparse
reads. Seven samples per arm describe this experiment, not production latency.

## Same-host controls with the merged module

On **each** host, the original driver also ran against the merged module in
shuffled order with the merged driver. These controls distinguish driver path
selection from module improvements. Speedup divides each host's control above
by its merged-driver median in the first table.

| Workload | Rows | Columns | Old driver + merged module A (ms) | B (ms) | Driver speedup A | B |
|---|---:|---:|---:|---:|---:|---:|
| Filtered derived top-K | 8,192 | 1 | 56.158 | 53.911 | 5.390× | 5.527× |
| Filtered derived top-K | 100,000 | 1 | 565.910 | 548.445 | 19.581× | 19.230× |
| Typed live append | 10,000 | 3 | 391.031 | 377.525 | 1.019× | 1.015× |
| Typed live append | 10,000 | 105 | 3206.003 | 3136.478 | 1.086× | 1.073× |
| Managed projection | 2,048 | 3 | 18.730 | 17.920 | 0.983× | 0.992× |
| Managed projection | 2,048 | 13 | 30.455 | 28.240 | 1.032× | 0.984× |
| Managed projection | 2,048 | 32 | 52.319 | 50.455 | 0.990× | 0.993× |
| Managed projection | 2,048 | 64 | 63.976 | 62.337 | 1.134× | 1.133× |
| Managed projection | 2,048 | 105 | 83.587 | 81.740 | 1.159× | 1.171× |

Dense driver gains against the already-improved module are **1.13–1.17×**;
the larger full-stack gains also include upstream shared streaming/typed HASH
export and page-density changes. `ARROW.HMGET.WIDE` now shares the module's
upstream streaming reader. This comparison does not isolate PR #1163 or #101.
Top-K driver gains are 5.39–19.58× on A and 5.53–19.23× on B; append gains are
1.02–1.09× on A and 1.02–1.07× on B. Sparse controls vary around parity, including
a 0.7% slowdown for 32 columns on B. See [summary.json](summary.json) for all
min/max values, paired ranges and descriptive 95% bootstrap intervals of paired
median speedups (10,000 resamples of seven within-repeat ratios). Ratios of
medians in these tables need not equal medians of paired ratios.

## Matched environment, indexing and clocks

Two fresh task-exclusive **m7g.2xlarge ARM64** instances, default/shared EC2
tenancy; these are not EC2 Dedicated Hosts. Each has an encrypted 100-GiB gp3
root, 3,000 IOPS and 125 MiB/s. Redis Software 8.8.0 RAM used one primary,
no replica, noeviction, a 4-GiB database, **active verified 4× QPF**, six Search
workers and `mnp`/32 connections. `make -C go redis-up` configured each fixture.
Both arms used strict CA/hostname-verified TLS over the same Linux loopback /
Docker published-port route. Server CPU affinity was 0–3 with 16 GiB; timed
clients used CPUs 4–7 with 4 GiB and no swap. Compiler containers were stopped.
[Environment/image identity](environment.json) · [resource verification](resources.json).

API settings were checked before every trial and at phase boundaries. Native
primary `CONFIG GET` verified **appendonly=yes / appendfsync=always** before
and after every phase, in addition to the API AOF-always policy. Both arms used
identical fixture/index definitions; source append indexed **all public fields
before timing**. Each insert issued exactly **79 bounded commands for 10,000
rows**: `ARROW.HINSERT.IF` for the original driver and `ARROW.HINSERT.TYPED.IF`
for the merged driver. The durability, index cost and batch size did not change.

- Managed projections: 2,048 rows, 105 stored Int64 columns; select 3/13/32/64/105.
- Immutable top-K: 8,192/100,000 rows, two Int64 columns,
  `WHERE c001 >= 23 ORDER BY c000-c001 DESC,c000 DESC LIMIT 100 OFFSET 7`;
  materialize `c000`. Merged metrics prove server top-K scanned every input row;
  100,000 rows use 13 pages and 1,391 local candidates before the global merge.
- Live append: 10,000 rows, 3/105 fields, exact Int64 and strings including integers
  above 2^53; every stored field is independently read with raw HMGET and checked.

Query clocks span ADBC `ExecuteQuery` through final fetch, output materialization
and reader release. Query assignment, fixture setup and independent exact
validation are excluded; each trial first runs an untimed warm query. Append
clocks span bound Arrow `ExecuteUpdate`, including conversion, submission and
acknowledgments; input construction/binding, setup and exact validation are
excluded. These are fresh synthetic loads, **not ClickBench**. There is no
PostgreSQL rerun here, no SQL-visibility clock for inserts and no claim about
Flex, replication, multishard or persistence-disabled performance. The older
README COPY and 100,000-row export tables retain their original different clocks.

## Source provenance and verification

The original reference is driver `3538ccb4a54e6349f726308f52379b886e68ebe8`
plus the frozen [automatic transaction batching patch](../2026-12-14/baseline-driver.patch)
(SHA-256 `c7295666178bfd7438a2bfa0bc26e1722ef45ccd082688b369def2d7cd0dfdf5`)
and its [three source-insert transaction tests](../../../source-insert-transactions/results/2026-12-14/sources/go)
from the earlier archive.
Its module is `d109dfbea6a12ff922a21add87cf27754fa74e1a` (0.10.0/native 10).
The same two public-API [workload test files](sources) from the pulled head are
compiled into both driver binaries. Go 1.27.5 and locked Rust 1.100.1 ARM64 builds
were used. Internal module source remains in its companion repository; only
source SHA-256 manifests and loaded-library identities are published here.

There are **360 trials: 315 measured and 45 discarded warmups** across nine
shapes: 72 original-stack trials on A, then 144 merged-module trials on each
host, with shuffled original/merged-driver order within every repeat. The
original full-stack phase precedes the crossover on A and is not interleaved;
the same-module controls are interleaved. All trials completed and validated,
with no selective sample removal. Three extra path/correctness smoke trials on
B are retained separately and excluded from these counts and medians.

Local merged-driver unit tests and `go vet ./...` passed. Both native builds
passed module tests (original: 120 passed/7 ignored; merged: 139 passed/8 ignored),
release compilation and package checks. Both merged Software fixtures passed
20 targeted groups/subtests covering typed buffers, exact values, malformed
requests, visibility/fallback, source failure handling, native ACLs and overflow.
See [build/source proof](build-proof.json) and [Software verification](verification.json).
Loaded module DSOs match packaged DSOs by SHA-256 in every journal. Per-trial
metrics and command observations verify the top-K and typed-source paths; dense
64/105-column merged projections record eight wide-HASH requests per trial.

Audit and reproduce the summary locally (standard-library Python only):

```sh
python3 benchmarks/arrow-three-features/merged_report.py \
  benchmarks/arrow-three-features/results/2026-12-15-merged
```

[Original stack A](original-stack-a.json) · [merged module A](merged-stack-a.json) ·
[merged module B](merged-stack-b.json) · [extra smoke B](smoke-b.json).
The exact [controller](controller.py) requires an externally verified exclusive
fixture, private `copy-hset` configuration, baseline/merged test binaries and
module packages. It clears the whole owned database/indexes between trials;
never run it on a shared database. Provision only after current company policy
validation and apply required tags at creation. Private ownership/policy values,
AWS identifiers, endpoints, credentials, licenses and operational logs are excluded.

## Resource lifecycle and estimate

Both instances terminated; **both root volumes and both primary network
interfaces were verified deleted**. Existing shared infrastructure was unchanged.
See [cleanup receipt](cleanup.json). Aggregate launch-to-verified-cleanup time was
0.843 instance-hours. The AWS Price List API returned
$0.3264/instance-hour; the conservative compute-only
estimate is **$0.275**. This excludes EBS, transfer, tax and credits
and is not an invoice. See [price lookup](price.json) and [cost estimate](cost.json).
