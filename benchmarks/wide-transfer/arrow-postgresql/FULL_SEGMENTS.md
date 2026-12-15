# Full-width insertion-ordered typed segment scans

December 15, 2026 follow-up to [typed filters and covered ordered output](SEGMENTS.md).
The earlier driver PR #1166 and module PR #102 are merged. This follow-up extends
coverage to the **complete 100,000 × 105-column fixture**, including its 12 timestamp
columns, while preserving the driver's insertion order. Draft follow-ups:
[driver #1168](https://github.com/redis/redis-adbc-driver/pull/1168) and
[module #103](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/103).

## Matched full-process results

Each cell is a median of six measured exports after one warmup per engine on each
of **two dedicated m7g.2xlarge Arm64 EC2 instances**. All 105 types, values and row
multiplicities were independently validated after every successful export. Every
Redis export also passed positional insertion-order validation.

| Campaign | Redis A (s) | PostgreSQL A (s) | Redis B (s) | PostgreSQL B (s) |
|---|---:|---:|---:|---:|
| Fresh baseline, prior merged implementation | 2.278 | 1.362 | 2.308 | 1.362 |
| First full segment implementation, scalar output | 2.276 | 1.349 | 2.299 | 1.366 |
| Same scalar binaries/data, segment output disabled | 2.372 | 1.362 | 2.380 | 1.351 |
| **Final segment output by column, automatic fastest** | **1.011** | **1.351** | **1.046** | **1.358** |
| Same final binaries/data, segment output disabled | 2.371 | 1.349 | 2.396 | 1.369 |

The final path uses **23–25% less elapsed time than PostgreSQL** on this fixture,
**55–56% less than the fresh Redis baseline**, and **56–57% less than its same-binary
HASH control**. These are observed medians, without a statistical-significance claim.
The scalar implementation barely improved on the earlier baseline: merely moving
HASH extraction out of the read was insufficient while every output cell still
passed through scalar SQL `Value` conversion.

The final path reads 150 typed pages, **zero row HASH pages**, and 128,680,112 bytes
of module IPC. The HASH control reads 98 typed HASH pages in 25 wire batches and
126,335,888 IPC bytes. Wire bytes are slightly larger for segments; avoiding HASH
extraction and scalar output conversion accounts for the useful architectural change.
Final segment output has 150 batches and a 99,326,800-byte IPC file. Output batches
are capped at 4,096 rows for both engines; native page boundaries can yield smaller
batches. File output and its framing cost are included in the primary clock.

## Timing, environment and provenance

Both engines use ADBC, identical quoted full-column SELECTs, and the same frozen
[benchmark worker](benchmark.py). The clock covers fresh spawned worker startup and
imports, reading the source file for its schema, connection, execute, full typed Arrow
fetch, IPC file output, connection close and worker shutdown. Source generation,
loading and complete result validation are outside the clock. No fsync is requested.
The harness adds segment counters and insertion-order assertions to the prior harness;
this exact harness/worker is used for all five campaigns here.

The deterministic [source generator](../../table-modes/slide4_live.py) produces IDs
1–100,000 and 105 columns: 24 int32, 25 int64 including ID, 32 strings, 12 date32 and
12 microsecond timestamps; logical Arrow size is 98,400,000 bytes. Every campaign
has the same source/schema/generator digest. This synthetic fixture is not ClickBench.
The scalar telemetry fix reused its complete loaded fixture without reloading. The
final column/manifest implementation uses fresh identical fixtures; its HASH control
reuses exactly those fixtures, driver/module binaries and server settings.

Both hosts run Redis Software 8.8.0 RAM, one 4 GiB noeviction shard, **active verified
4× QPF**, six Search workers, `mnp` routing and 32 connections. Setup uses
`make -C go redis-up`; effective Software/QPF/TLS/RESP3 settings are verified before
every timed export and after each campaign. Redis uses verified TLS and authenticated
RESP3. PostgreSQL 18.7 uses ADBC binary COPY, a 4 MiB batch-size hint and 128 MiB
shared buffers. Its plan is `Seq Scan on wide (cost=0.00..13544.00 rows=100000 width=888)`.

The Linux client and PostgreSQL share the Software network namespace; PostgreSQL
uses local plaintext. Server containers use CPUs 0–3 (Software 16 GiB, PostgreSQL
8 GiB); clients use CPUs 4–7 and a 4 GiB limit. These are task-exclusive instances
with normal shared EC2 tenancy. The comparisons retain this transport/memory
asymmetry. Python packages are PyArrow 26.0.1, ADBC manager/PostgreSQL 1.13.0,
redis-py 8.2.0 and hiredis 3.5.0. Resource/image IDs, dependency/build settings,
source hashes, full timings, native counters and plans are in the sanitized receipts.

Frozen runtime revisions:

| Campaign | Driver | Module |
|---|---|---|
| Baseline | `b09fecd62d085b11e84bca451a6a3a2e7109463e` | `3b845d27451a130c65938dbeca756e22718896cb` |
| Scalar segments | `38569bccf1c4890aaa4225daab5829c2097fceae` | `6f782177f853f07930ed4a535baf203e4f68e448` |
| Final arrays/lean manifests | `525cbde3dd51aacb0407e7363cc926317d8b9432` | `6f782177f853f07930ed4a535baf203e4f68e448` |

Baseline runtime sources are identical to the merged driver/module implementation;
subsequent integrated main changes through driver `5eeac38d` are documentation and
benchmark records. Later PR documentation commits do not change measured runtime.
Controls keep typed HASH enabled; they set only `REDIS_ARROW_SEGMENT_PROJECT=0`
and `REDIS_ARROW_TYPED_FILTER=0` (the latter is unused by this predicate-free query).
Final automatic client optimization overrides are empty; no second opt-in is used.

## Implementation and boundaries

`ARROW.SEGMENT.PUT.V3` independently advertises 128 fields and native Arrow
Timestamp arrays, including exact seconds/milliseconds/microseconds/nanoseconds
and time-zone annotations. Legacy PUT/V2 keep their 16/24-field/type contracts.
RDB persists typed IPC and AOF selects V3 for timestamps or more than 24 fields.
Upgrade nodes that can load/replay V3 pages before publishing the expanded schemas.
PROJECT accepts 128 unique fields and 32 KiB JSON, keeping its one readonly declared
key, existing bounded worker queue, 4,096-row slice and 2 MiB IPC reply limits.

Fresh eligible managed Arrow loads automatically capture a separate insertion-ordered
projection in fastest, alongside existing sorted reducer pages. Both page sets share
one immutable generation, contiguous registered keys, writer fences, pins and GC.
A scan never infers physical row IDs from sorted positions or public values.
Admission retains the existing integer/date leading field and at least two eligible
sorted-projection columns. Insertion manifests keep coverage/page counts rather than unused range bounds and
reducer statistics. Existing generations are not backfilled.

The driver validates exact IPC framing, field names, physical types/units/scales
and row counts. Compatible int64/timestamp/decimal output arrays retain the decoded
Arrow buffers. Integer/date narrowing checks range; dictionary strings expand once
per column, preserving NULL dictionaries, empty strings and embedded NULs. Arrays
retain their buffers across slices and reader release. Output coercions, literals
or explicit byte budgets retain scalar output and its existing sizing rules.

Only complete covered pinned single-generation reads qualify. Default scans use
insertion pages; an explicit matching ascending ORDER BY (NULLs first) uses original
sorted pages. Overlays, predicates, limits/offsets, unsupported types, partial coverage,
private/partition/retained sources and missing capabilities keep HASH execution.
A completed native unknown-command/permission refusal before output permits the
original planner fallback. Lost replies, malformed IPC and failures after output
starts abort. `standard` and the explicit disable override retain earlier strategies.

The tradeoff is extra capture work and stored columns at load/publication time.
Driver capture remains bounded at 384 MiB, published pages at 1 MiB and both page
sets at 256 pages combined; the module retains its shared 256 MiB segment budget.
Capacity refusal can abort private publication under the existing budget contract.
Loading performance and a total load-plus-read break-even point were not measured.

## Verification, experiments and review

- Final driver: **65 selected top-level race tests per host**, no skips, and
  `go vet ./...`. Coverage includes full 105-column multi-page scrambled insertion
  order, four timestamp units, exact integers above 2^53, NULLs/NUL strings,
  standard/fastest/override routing, byte-budget fallback, writer-publication
  fallback, strict IPC and independent/truncated optional capabilities.
- Module: **126 segment Rust unit tests passed**; eight pre-existing dedicated
  executor microbenchmarks were ignored and 15 non-segment tests filtered out.
  Both projection tests passed. Packaging/native/proxy registration check passed.
  Driver function generation/inventory checks and local vet passed.
- Both hosts passed legacy/typed HASH protocol matrices at 12/13/24/25/105/512
  fields, typed-filter matrices, 105/128-column timestamp IPC and native RDB round
  trips, 129-field rejection, HMGET and segment-key denial/grant, full 105-column
  native PROJECT denial fallback, typed-HASH denial fallback, and automatic
  ingestion/read fallback when V2 or V3 publication grants are denied.
- All **140 successful wide exports** (120 measured, 20 warmups) passed full typed
  validation; all Redis outputs also passed insertion-order validation. Loaded
  module/built binary/source hashes matched. The separate untimed native-counter
  controls validate zero row HASH fields for segment output versus 10,700,000
  fields for HASH output. Their execute/fetch clocks exclude startup/IPC file output
  and run outside the benchmark container memory limit; they are not primary timings.

Two initial scalar warmups at driver `8032fd63` stopped because the new route failed
to update the common scan-row metric. Neither completed a measured repeat. The
counter fix (`38569bcc`) adds a regression assertion; both excluded warmup IPC
outputs were subsequently validated in full, including order. Their failed receipts
remain nested in scalar evidence. They are excluded from reported medians. A setup
reference/push mismatch, a private controller quoting error, an ACL-readiness race,
and an offline environment-receipt collector bug were corrected before their
dependent checks; no completed final timed trial was discarded or retried.

Self-review followed REVIEW.md: SQL types/NULLs/precision/order, immutable visibility,
partial publication, cancellation and Arrow ownership; declared-key/native ACLs,
namespace isolation and non-replaying failure paths; automatic defaults and measured
tradeoffs/provenance. This is agent review, not human maintainer approval.

The [offline audit](audit_full_segments.py) checks all five campaigns, exact fixtures,
matching timing/resource/build settings, same-binary controls, routing/counters,
test/ACL evidence and excluded warmups. [Audit receipt](results-ec2-full-segment-2026-12-15/audit.json),
[Host A](results-ec2-full-segment-2026-12-15/final-wide-a.json),
[Host B](results-ec2-full-segment-2026-12-15/final-wide-b.json),
[Host A checks](results-ec2-full-segment-2026-12-15/wide-a-evidence.json),
[Host B checks](results-ec2-full-segment-2026-12-15/wide-b-evidence.json), and
[cleanup/cost](results-ec2-full-segment-2026-12-15/cleanup.json) are retained.
Operational logs/configuration, ownership/policy details and infrastructure identifiers
remain private. Both owned EC2 instances, root volumes and interfaces are removed;
existing network/IAM resources are preserved.

The recorded compute-only upper bound is $0.4869 at $0.3264 per host-hour; EBS, network, taxes and billing adjustments are excluded.
