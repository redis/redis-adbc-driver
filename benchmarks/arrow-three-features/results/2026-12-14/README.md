# Arrow module and driver results — 2026-12-14

All three features are implemented in Arrow module 0.11.0 and selected
**automatically by `fastest` for eligible inputs**. Measured Go/module sources and the subsequent overflow-error normalization
fix are both archived. No new performance
opt-in is required. `standard`, older modules, unsupported schemas and unsafe
visibility/routing cases keep their existing implementations.

The final comparison shows **1.35–1.88×** for dense wide reads,
**5.26–19.43×** for derived filtered top-K, and **1.02–1.08×** for typed source
insertion. These results compare against the actual current driver, including
its previous automatic transaction batching and packed Arrow source transport.

| Workload | Rows | Selected/inserted columns | Current ms | Candidate ms | Current / candidate |
| --- | ---: | ---: | ---: | ---: | ---: |
| Filtered derived top-K | 8,192 | 1 | 53.796 | 10.235 | 5.256× |
| Filtered derived top-K | 100,000 | 1 | 554.519 | 28.541 | 19.429× |
| Typed live append | 10,000 | 3 | 379.506 | 373.332 | 1.017× |
| Typed live append | 10,000 | 105 | 3139.777 | 2920.932 | 1.075× |
| Managed projection | 2,048 | 3 | 18.609 | 18.015 | 1.033× |
| Managed projection | 2,048 | 13 | 28.230 | 29.538 | 0.956× |
| Managed projection | 2,048 | 32 | 50.892 | 50.584 | 1.006× |
| Managed projection | 2,048 | 64 | 84.004 | 62.264 | 1.349× |
| Managed projection | 2,048 | 105 | 155.718 | 82.987 | 1.876× |

Values are medians of seven measured repetitions on the **same candidate host**,
with shuffled current/candidate order. The current binary also ran on the
separate old-module host. The final legacy-API control differs from that host
by −2.37% to +0.22% across these cells. Full samples, paired ranges and descriptive
paired-median bootstrap intervals are in [summary.json](summary.json); seven
samples per arm are a small experiment, not a production latency guarantee.

The 13-column unchanged-API control was **4.6% slower** in the final sweep.
The 3/32-column controls were 3.2% faster / 0.6% faster. No new wide command runs
in these controls and no acceleration claim is made for them. The initial broad
wide-command prototype also regressed sparse projections by about 2%; the final
density guard retains the prior API for sparse reads. The residual 13-column
control regression remains visible in the published data.

## Matched conditions and timing

Two fresh, task-exclusive `m7g.2xlarge` ARM64 instances, AWS default/shared tenancy,
encrypted 100-GiB gp3 roots (3,000 IOPS / 125 MiB/s). These are dedicated to this
task, not EC2 Dedicated Hosts. See [resource verification](resources.json).
Redis Software RAM used one primary, no replica, no eviction, a 4-GiB database,
active **verified 4× QPF**, six Search workers, `mnp`/32 connections, and verified
TLS to the loopback database endpoint. Server CPU affinity was 0–3 with 16 GiB;
client affinity 4–7 with 4 GiB and no swap. The compiler container was stopped
during timing. Both sides used the same pre-existing index definitions.

Both API state and the primary's effective `appendonly=yes` / `appendfsync=always`
were verified before/after each phase; active 4× QPF and the other API settings
were checked before every trial. This is an AOF-always comparison. It makes no
claim about persistence-disabled, replicated, multishard or Flex performance.
These are fresh synthetic loads, not ClickBench reruns.

Insert timing spans bound Arrow `ExecuteUpdate`, including conversion, sending
and acknowledgments. Query timing spans `ExecuteQuery` through final fetch,
output materialization and reader release. Setup, input construction/binding,
query assignment and exact independent validation are outside timing. Each
query trial has an untimed warm query. All requested output/inserted fields are
validated exactly; integers above 2^53 are included in source inserts.

There are **384 timed trials: 336 measured and 48 discarded full-trial warmups**.
The initial sweep has 168 trials; the final sweep repeats all three features,
adds 3/64-column controls, and has 216 trials. Every cell has seven measured
repetitions plus one discarded repetition. An additional three correctness smoke
trials verify the final driver against module 0.10, with no new paths used.

## What changed

- `ARROW.HMGET.WIDE` retains requested values during one bounded traversal of a
  dense managed HASH. It preserves HMGET authorization, witnesses, binary values,
  duplicate fields, missing/NULL values and native fallback. The driver batches
  dense projections and retains its previous strategy for sparse ones.
- `ARROW.HINSERT.TYPED[.IF]` keeps native Arrow column buffers typed through the
  driver, then shares the original native HSET/guard/ACL/OOM/propagation loop.
  Complete-schema exact-type source appends avoid Go row/value/string images.
  Source commands stay bounded to 128 rows / 1 MiB. Both current and candidate
  issue 79 batch commands for 10,000 rows; the improvement is not a durability or
  transaction-size change. Existing managed ingestion remains unchanged.
- `ARROW.SEGMENT.TOPK` evaluates supported Int64 predicates/order expressions in
  immutable projected pages, retaining bounded local candidates for a global
  merge before OFFSET/LIMIT. It checks arithmetic overflow, NULLs, observable ties,
  leases, manifests and replies. Overlays/deletes, unsupported shapes, Flex,
  restricted readers and SQL RBAC keep their existing visibility paths.

Scan metrics prove final dense commands and top-K were selected. The 100,000-row
query scans 13 projected pages and returns 1,391 local candidates before global
LIMIT 100 OFFSET 7. Source transport hooks prove `ARROW.HINSERT.TYPED.IF` on the
candidate and `ARROW.HINSERT.IF` on the current binary. Loaded module libraries
match the packaged artifacts by SHA-256; the wide-scan module counter also proves
that actual HASH traversal ran. See the module proof receipts.

## Validation and reproduction

Go unit suite and `go vet ./...` pass. Native ARM64 locked Rust tests pass
(125 passed, 7 ignored), release build succeeds, and the Software package command
inventory/routing/version test passes. Software integration tests exercise exact
large integers and all supported primitive widths, sliced buffers, strings/binary,
NULL versus empty, listpack/hashtable parity, duplicate projections, malformed
requests, stale guards, collisions, lost replies, cancellation, acknowledged-tail
fallback, unmanaged writes, native ACL enforcement, optional command fallback,
projection visibility and integer-overflow SQLSTATE. No uncertain mutation is
replayed. After the timed source freeze, the stronger overflow test found that this
error path needed an ADBC error instead of the internal SQL error type. The
[one-line normalization fix](post-benchmark-overflow-fix.patch) changes only a
rejected overflow response; successful measured paths are unchanged. The full
Software tests and three additional successful-path smoke trials were rerun.
The release overlay also strengthens the test and arranges imports. Apply
`sources/release` after `sources/final` for the delivered source.

Driver parent: `3538ccb4a54e6349f726308f52379b886e68ebe8`, plus the frozen
[previous transaction patch](baseline-driver.patch) and its three test files.
Module parent: `d109dfbea6a12ff922a21add87cf27754fa74e1a` (0.10.0).
Apply the overlays under [sources](sources) to those parents and compile the same
public-API workload tests into both driver binaries. Go 1.27.5 and Rust 1.100.1
were used on Linux ARM64 with locked dependencies. The original source manifests,
all initial/final journals, binary hashes and controller are retained here.
The exact module overlay is retained in the internal companion repository;
this public archive includes its source manifest and library hashes.
`report.py` validates the trial counts, QPF/durability boundaries, results and
path evidence before regenerating the summary. Private policy, owner/tag values,
resource IDs, endpoints, credentials and licenses are excluded.

Cleanup verification is recorded in [cleanup.json](cleanup.json).
