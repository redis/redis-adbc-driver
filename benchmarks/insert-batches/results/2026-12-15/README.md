# Configurable Arrow source insert batches — December 15, 2026

The driver and Arrow module now negotiate a configurable row ceiling. The
selected automatic `fastest` default and module default are **4,096 rows**.
`standard` stays at 128. All correctness/resource/latency admission checks passed
for the rebuilt automatic default on both hosts. No extra performance opt-in is
needed on eligible Arrow-backend source writes with the new module.

## Final automatic-default confirmation

Medians of seven measured repeats after one discarded full-trial warmup. One
bound Arrow ExecuteUpdate inserts 10,000 fresh rows. Timing includes conversion,
framing, transport, guards, sending and acknowledgment; construction/binding,
setup, index creation and complete independent validation are outside timing.
A separate native GET client samples latency during the timed insert.

| Insert fixture | 128 rows A (s) | Auto A (s) | Speedup A | 128 rows B (s) | Auto B (s) | Speedup B |
|---|---:|---:|---:|---:|---:|---:|
| 10,000 rows × 3 fields | 0.378 | 0.128 | 2.95× | 0.379 | 0.130 | 2.91× |
| 10,000 rows × 105 fields | 2.920 | 2.672 | 1.09× | 2.931 | 2.680 | 1.09× |

All inserted values are validated with raw HMGET, including exact integers above
2^53. Fixtures use either two Int64 fields and one string or 49 Int64 fields and
56 strings. `__key` is an additional input key field. Every public field has its
Search index created before timing. The final binary runs automatic selection;
its same-host control explicitly requests 128. Order is shuffled every repeat.

## Latency tradeoff and actual command sizes

| Fixture | 128 GET p99 A/B (ms) | Auto GET p99 A/B (ms) | Auto maximum A/B (ms) | Commands: 128 → auto |
|---|---:|---:|---:|---:|
| 3 fields | 4.55 / 4.63 | 40.01 / 40.46 | 40.01 / 40.46 | 79 → 3 |
| 105 fields | 36.60 / 36.64 | 86.94 / 88.46 | 89.17 / 92.46 | 79 → 32 |

The observer issues a same-hash-tag/shard **GET**, not proxy-local PING. Its target
sampling interval is 5 ms (200 Hz), with one outstanding request; achieved rate
falls while GET blocks. Only GETs started during ExecuteUpdate are retained,
including those that finish after acknowledgment. Values are checked exactly.
It uses an independent verified-TLS connection in the same bounded Go process.
All raw samples are retained; p99 uses nearest-rank over all seven repetitions.
Small sample counts, especially narrow fast cases, limit tail precision.

This deliberately accepts higher neighbor latency for insert throughput. The
pre-recorded criteria require every host/shape to validate, have no OOM and obey
resource budgets, with observed aggregate GET p99 <=100 ms and maximum <=250 ms.
These are selection bounds for these fixtures, not production latency guarantees.
The 512-row wide case improves throughput but reaches about 128–129 ms p99 and
is excluded. Explicit `128` remains available with fastest's other optimizations.

## Complete ceiling sweep

Each host ran 128/256/512/1024/2048/4096/8192 at both widths, with one discarded
warmup and seven measured repeats per cell. All requested ceilings remain in the
archive, including excluded candidates. Throughput selection minimizes geometric
mean elapsed time across both hosts/shapes among admissible candidates.

Live ingestion already uses **4,096-row validation/conversion windows**. Keeping
that boundary preserves existing partial-write behavior. Thus 4,096/8,192 choose
the same live implementation here; the smaller ceiling is preferred and both
aliases must pass latency admission. The module's actual 8,192-row acceptance
and 8,193-row pre-write rejection are separately tested on Software. Unmanaged
source inputs need not have the same live-window bound.

The byte budget and 65,536-cell work bound further limit wide commands. The
existing typed encoder reduces a chunk when it exceeds the byte budget; this
can make effective command sizes nonmonotonic in the requested ceiling. The
4096-row default yields 3 narrow / 32 wide data commands versus 79 at 128 for
this fixture. The row setting is a ceiling, not an exact fill promise.

### 3-field sweep

| Ceiling | A (s) | B (s) | GET p99 A/B (ms) | GET max A/B (ms) | Data commands A/B | Admissible |
|---:|---:|---:|---:|---:|---:|---|
| 128 | 0.375 | 0.377 | 4.63 / 4.53 | 4.91 / 6.03 | 79 / 79 | yes |
| 256 | 0.255 | 0.254 | 5.30 / 5.18 | 5.65 / 5.45 | 40 / 40 | yes |
| 512 | 0.191 | 0.190 | 7.98 / 8.38 | 8.06 / 8.92 | 20 / 20 | yes |
| 1,024 | 0.158 | 0.158 | 13.99 / 13.60 | 14.65 / 14.72 | 10 / 10 | yes |
| 2,048 | 0.139 | 0.140 | 23.93 / 22.99 | 24.23 / 23.30 | 5 / 5 | yes |
| 4,096 | 0.127 | 0.128 | 40.60 / 39.56 | 40.60 / 39.56 | 3 / 3 | yes |
| 8,192 | 0.128 | 0.129 | 39.47 / 39.21 | 39.47 / 39.21 | 3 / 3 | yes |

### 105-field sweep

| Ceiling | A (s) | B (s) | GET p99 A/B (ms) | GET max A/B (ms) | Data commands A/B | Admissible |
|---:|---:|---:|---:|---:|---:|---|
| 128 | 2.925 | 2.919 | 36.99 / 36.76 | 38.42 / 37.86 | 79 / 79 | yes |
| 256 | 2.717 | 2.708 | 67.85 / 67.96 | 71.74 / 70.48 | 40 / 40 | yes |
| 512 | 2.592 | 2.579 | 129.22 / 128.07 | 129.97 / 130.18 | 20 / 20 | no |
| 1,024 | 2.686 | 2.678 | 88.72 / 88.52 | 92.06 / 90.02 | 32 / 32 | yes |
| 2,048 | 2.688 | 2.679 | 87.82 / 87.00 | 89.48 / 90.92 | 32 / 32 | yes |
| 4,096 | 2.686 | 2.677 | 88.74 / 86.99 | 89.82 / 90.84 | 32 / 32 | yes |
| 8,192 | 2.685 | 2.678 | 88.60 / 86.83 | 89.78 / 88.96 | 32 / 32 | yes |

## Configuration and safety contract

Driver database/connection string option:

```text
adbc.redis.arrow_insert_batch_rows=auto
adbc.redis.arrow_insert_batch_rows=128
```

Accepted values are `auto` or 1..8192. Auto selects 4,096 in fastest, 128 in
standard. It applies to optional packed v1 and typed v2 source HASH insertion;
native-backend batching, managed snapshot publication, Arrow result batch sizes
and the separate ARROW.INGEST command retain their own controls.

Arrow module **0.12.0 / native version 12** registers the mutable numeric Redis
configuration `arrow.hash-insert-max-rows`, 128..8192, default 4,096. On Software,
apply custom configuration through the authorized native-primary operational
path on each shard; the database proxy may reject CONFIG. Runtime overrides are
local operational state, not application RDB/AOF data; verify after maintenance.

```text
CONFIG GET arrow.hash-insert-max-rows
ARROW.HINSERT.LIMITS <destination-key>
# [1, 4096, 1048576, 65536]
```

The read-only limits command declares its destination key so it routes to the
write's owning shard. The driver negotiates before source writes and clamps to
the module row ceiling, **1 MiB combined payload/key/guard bytes**, **128 fields**
and **65,536 decoded cells**. The cell bound prevents compact Boolean/NULL
buffers from creating excessive decoded work. Every bound is checked before
row-sized decoding/mutation. Existing native ACL/OOM/propagation, registration
guards, NULL/empty distinctions and exact values are retained.

Old modules, missing optional capability replies and definite optional-command
ACL refusals use at most 128; key ACL failures, malformed capability replies and
I/O errors stop. No uncertain mutation is replayed. A concurrent admin ceiling
reduction can reject a later chunk before its writes; already-acknowledged rows
remain and execution stops. Software tests cover that boundary explicitly.
Standard/unsupported/Flex/routing/visibility safeguards remain in force.

## Environment and verification

Two fresh task-exclusive EC2 **m7g.2xlarge ARM64** instances, default/shared
tenancy (not EC2 Dedicated Hosts), matching encrypted 100-GiB gp3 roots,
3,000 IOPS / 125 MiB/s. One Redis Software 8.8.0 RAM primary per host, no replica,
4-GiB noeviction database, **verified active 4× QPF**, six Search workers and
mnp/32 connections. Setup uses `make -C go redis-up`. Server CPUs 0–3/16 GiB,
client CPUs 4–7/4 GiB, no swap; compilers stopped during timing.
All data connections use CA/hostname-verified TLS over Linux loopback and Docker
published ports. API settings and native `appendonly=yes` / `appendfsync=always`
are checked before each trial and at phase boundaries. No durability or index
cost is removed from the comparison.

The sweep uses a configured module admission ceiling of 8192. Both fixtures are
recreated for the final rebuilt module so Software cannot reuse a cached upload
of the same version. Final automatic runs verify the module's actual default
ceiling is 4,096, without a per-run row override. Libraries loaded on each primary
match packaged artifacts by SHA-256 before and after both phases.

There are **288 matrix trials: 252 measured and 36 discarded warmups**: 224
sweep trials plus 64 final confirmation trials. Eight additional smoke trials
are separate. All completed and passed every stored-field check; no trial was
selectively removed. See all [sweep A](sweep-a.json), [sweep B](sweep-b.json),
[final A](final-a.json), [final B](final-b.json) and [summary](summary.json).

Local driver unit tests and vet passed. Native ARM64 module tests passed on both
builds/hosts: **142 passed, 8 ignored**. Locked release/package checks passed.
Both final Software fixtures passed **24 targeted groups/subtests**, covering
large/excessive requests, runtime ceiling reduction and acknowledged-prefix
handling, malformed/byte-heavy payloads, optional fallback, native ACLs,
cancellation, lost replies, exact primitive buffers and overflow. These are not
a claim to the entire Software integration suite or a production latency SLA.
Client cgroup OOM counters and server memory/health evidence are retained.

## Exact source and reproduction

Base driver: `5eeac38dbd4ca065862848dd312ca256e3a911ff`; module:
`1120c4f8875db73ccbea13dd072b30cd08e138dd`. Sweep/final candidate trees and exact overlay
hashes are in the journals and source-pin receipts. The [sweep driver overlay](sweep-driver.patch)
and [final driver overlay](final-driver.patch) reconstruct the measured driver
sources. Frozen [controller, helper and reporter](sources) are retained. Internal
module overlays remain in the companion repository; source manifests and loaded
library hashes are published here. Later documentation-only changes do not
relabel measured implementation sources.

```sh
python3 benchmarks/insert-batches/report.py \
  benchmarks/insert-batches/results/2026-12-15
```

The destructive controller requires an externally verified exclusive fixture
and private credentials/artifact receipts. Never point it at a shared database.
Provision only after company policy verification with creation-time tags on
instances, roots and interfaces. Private policy references, owner values,
credentials, licenses, AWS identifiers and raw operational logs stay private.
These are synthetic Go ADBC source appends with a concurrent canary; no ClickBench,
Flex, PostgreSQL rerun, C/Python ADBC overhead or SQL visibility clock is claimed.
Historical COPY/results retain their actual inputs, settings and source pins.

## Resource lifecycle and cost

Both instances terminated; **both root volumes and both primary network
interfaces are verified deleted**. Existing shared infrastructure was unchanged.
See [cleanup receipt](cleanup.json). Aggregate launch-to-verified-cleanup time is
1.857 instance-hours. At the AWS Price List API rate of
$0.3264/instance-hour, the conservative compute-only estimate is
**$0.606**, excluding storage, transfer, tax and credits. It is not an invoice.
[Price lookup](price.json) · [cost estimate](cost.json).
