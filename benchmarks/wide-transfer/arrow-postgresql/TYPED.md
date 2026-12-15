# Streamed HASH extraction and typed batch export

December 14 follow-up (UTC runs December 15). Two fresh dedicated m7g.2xlarge
Arm64 EC2 hosts, Redis Software 8.8.0 RAM with active verified 4x QPF, PostgreSQL
18.7. These are development candidates and warm single-client exports.

| Complete 100K × 105-column export, median seconds | Host A | Host B |
|---|---:|---:|
| Fresh prior optimized baseline | 2.424 | 2.413 |
| Rejected typed prototype | 2.567 | 2.588 |
| Prototype, same binaries/data, typed disabled | 2.396 | 2.389 |
| Final streamed extraction + compact typed export | 2.325 | 2.329 |
| Final, same binaries/data, typed disabled | 2.352 | 2.337 |
| PostgreSQL ADBC, final typed campaign | 1.346 | 1.347 |

The final candidate reduces elapsed time **4.1% / 3.5%** against the fresh baseline.
Typed mode itself improves only **1.1% / 0.35%** against the final binary control;
these small differences do not establish statistical significance. PostgreSQL
remains about **1.73× faster**. The original prototype was slower and is retained
in the evidence. Compact fallback buffers and larger typed pages recovered that
regression; most of the final gain also exists in the streamed binary path.

## Matching boundaries and provenance

The unchanged benchmark uses the same deterministic 100,000-row, 105-column
98,400,000-byte logical Arrow source and explicit-column SQL. Both engines use
ADBC. The primary clock includes a fresh Python worker's startup/imports, full
source read for schema, connection, execute, complete typed Arrow fetch, local
IPC file output and worker shutdown. Generation/loading and full result validation
are outside timing. IPC writing has no fsync. One warmup and six alternating
measured exports per engine per host give 28 exports per campaign. All five
campaigns completed: **140 full exports, 120 measured**, with every field type,
value and multiplicity validated after sorting by id. No timed export failed or
was replayed.

Each host gives servers CPUs 0–3 and clients 4–7. Software has a 16 GiB container
and one 4 GiB noeviction database; PostgreSQL has 8 GiB and 128 MiB shared_buffers;
the client has 4 GiB. Linux clients and PostgreSQL share Software's network
namespace. Redis uses verified TLS/authenticated RESP3; PostgreSQL is local
plaintext. Software/QPF/6 Search workers/mnp routing/32 connections are verified
before every trial and postflight. Redis uses backend arrow, stream 4096,
aggregate pushdown none and telemetry disabled; PostgreSQL uses binary COPY with
a 4 MiB hint. Both produce batches of at most 4096 rows. PostgreSQL's plan remains
`Seq Scan on wide`; its ADBC export uses binary COPY. This task does not change
its execution or claim equivalent storage layouts.

Baseline: driver `fbbcd394beb86d7a12d6966ef3c97736cf302341`, module
`ab1f2acfe1d94fa5e9ee80631e0977440bd47d49`. The baseline driver was rebased onto
current main before timing; earlier reports keep their historical revisions.
Rejected prototype: driver `e3d5eb4c`, module `61936be`. Final measured driver:
`28f345df5ac6f8f13fef1dc940ddca2fe2667b03`; measured Rust module:
`aa28a66ba1f1838c4c33fb54415821ca45dc1fca`. Module test-only follow-up `8f5387d`
corrects the test's Arrow Null validity check; Rust source and measured binary
are unchanged. Reports include full revisions, loaded binary hashes, source
hashes, image digests, packages, fixture hashes and per-trial timings. Client
images were built independently on each host; package versions match.

## Implementation and remaining overhead

The module streams selected dense HASH values directly from synchronous ScanKey
callbacks into Arrow builders, removing retained per-value RedisString objects.
Complete native HMGET ACL authorization happens before opening each key. Seen
slots handle duplicate fields/scan entries, with bounded HashGet for unseen
slots. Sparse/expiring HASHes, optional API absence, missing/wrong-type keys and
native permission behavior retain existing fallbacks. Filtered paths keep their
existing row/predicate implementation.

The additive readonly `ARROW.HMGET.TYPED packed-fields kinds key...` accepts a
binary/strict-int64 mask and up to 1024 keys, 512 fields, 1 MiB request and the
existing 8 MiB IPC reply budget. Kind 1 returns an Int64 column plus exact binary
fallback for unparsed bytes. A batch without exceptions uses an Arrow Null
fallback column, avoiding offset/validity allocation; a late exception lazily
creates Binary buffers and backfills preceding nulls. SQL NULL has neither
representation. Identity/deletion/default markers stay binary. The driver still
owns SQL coercion, legacy representations, overflow errors, defaults and NULLs.
It validates mixed IPC before use and discovers the command independently.
Absent capability or a completed native optional-command refusal uses the binary
path after draining replies/releasing records. Malformed IPC or uncertain I/O
never triggers that fallback. `REDIS_ARROW_TYPED_HASH=0` disables typed export.
Larger pages retain request/reply bounds and refusal splitting, but can occupy
the Redis command thread longer per call.

Untimed diagnostic full reads on both hosts recorded:

| Final module path | IPC bytes | HASH pages | Wire batches | Total module time A / B |
|---|---:|---:|---:|---:|
| Typed | 126,335,888 | 98 | 25 | 1.658 / 1.677 s |
| Binary | 168,685,048 | 391 | 49 | 1.638 / 1.642 s |

Typed IPC shrinks 25.1%, but server parsing consumes the savings. Both paths visit
10.7 million requested fields. The streamed read counter includes callback
parsing/buffer append, so it cannot be compared as pure extraction time with old
counters. These diagnostics exclude worker startup/output and are separate from
the primary timings. HASH traversal still dominates; typed export alone does
not approach PostgreSQL's tuple-to-binary-COPY path.

Useful next experiments are extending the **existing** HASH filter operators to
mixed typed output, then extending existing segment execution to typed projected
batches with visibility masks. Those could reduce returned rows or repeated HASH
traversal for eligible workloads. Native int32/date/timestamp buffers may reduce
IPC further but need exact SQL encoding/error/NULL proofs. None is measured or
claimed implemented here; persistent columnar caches would also require explicit
invalidation and snapshot ownership design.

## Validation and review

Both hosts passed the selected Go driver race suite (50 top-level tests), vet,
module Go race regressions at widths 12/13/24/25/105/512 for listpack and hashtable,
and both binary/typed Python protocol matrices, with no skips in those selections.
Coverage includes actual NUL/0xff bytes, exact large integers, NULL/empty/missing,
duplicates, sparse/expiry/long names, wrong type, overflow/legacy fallback, malformed
IPC, budgets, capability truncation, cancellation/ownership and defaults.
An untimed full-value query advertised the typed command but denied its ACL and
proved native binary fallback. Temporary ACL resources were removed.

An initial compact-module test failed before timing because Go Arrow NullArray's
IsNull does not express its physical Null type; the test now checks that type
explicitly, as the driver already did. The rejected prototype's first untimed
ACL check encountered management readiness after creating a user; its resources
were cleaned and only that untimed check was repeated after readiness. Neither
incident changes a timed result. Historical prototype test source is archived.

Self-review covered correctness/lifecycle, authorization/ownership and evidence
per REVIEW.md. This is agent review, not human approval. Local focused race/vet
and offline benchmark audits supplement the dedicated Software checks. Temporary
instances and root volumes are removed; [cleanup and compute cost](results-ec2-module-2026-12-14/cleanup.json)
exclude EBS/network/tax charges. Operational artifacts remain private.

Run `python3 benchmarks/wide-transfer/arrow-postgresql/audit_typed.py` to check all
five campaigns and same-binary controls. See [audited results](results-ec2-module-2026-12-14/comparison-audit.json),
[host A validation/profile](results-ec2-module-2026-12-14/wide-a-final-evidence.json)
and [host B validation/profile](results-ec2-module-2026-12-14/wide-b-final-evidence.json).
The [previous driver profile](PROFILE.md) and [original module comparison](README.md)
remain historical evidence.
