# Typed filters and covered segment output

Historical campaign: the later [full-width insertion-ordered follow-up](FULL_SEGMENTS.md)
covers all 105 columns and timestamps. Results and limitations below describe
this earlier revision.

December 15 follow-up to [the compact typed HASH export](TYPED.md). This adds
mixed typed output to existing HASH filters and a typed projection command over
already-published immutable segment pages. Original PRs [driver #1161](https://github.com/redis/redis-adbc-driver/pull/1161)
and [module #98](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/98)
were merged before this work; follow-up [driver #1166](https://github.com/redis/redis-adbc-driver/pull/1166)
and [module #102](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/102)
carry these changes.

The unchanged **100,000 × 105-column export** exceeds the existing 24-column
segment projection ceiling and includes unsupported projection types. It still
uses typed HASH reads. New segment coverage must not be credited with speeding
up that full scan. A separate `SELECT id,i32_0 FROM bench.wide ORDER BY date_0 NULLS FIRST` diagnostic on the
same dataset exercises complete covered columns without revisiting HASHes.

## Implementation

`ARROW.HASHFILTER.TYPED packed-fields kinds plan key...` preserves existing
filter plans, native HMGET authorization, predicate-first staging and exact
row/deletion validation. Predicate and output reuse the same Reader row image.
The reply uses the existing binary/Int64/Arrow Null contract, including exact
unparsed fallback bytes. The driver requests numeric fields only under canonical
integer metadata. Positional decoding consumes owned int64 scalars directly;
other row-map consumers preserve compatibility through decimal rendering.
Completed optional-command refusals can use binary HASHFILTER after all replies
are drained. Transport loss and malformed IPC never trigger fallback. Existing
request/reply/page limits, inline plan recovery and reply refusal splitting remain.

`ARROW.SEGMENT.PROJECT key {"fields":["column"],"offset":0,"rows":4096}`
projects and slices an existing typed page. It retains an owned Arc while the
existing bounded worker queue serializes the result. It accepts up to 24 unique
existing columns, an 8192-byte plan and 4096 output rows, validates slice bounds,
and caps IPC output at 2 MiB. Redis authorizes the declared physical key before
invocation. No row HASH is opened and no persisted segment format changes.

The driver admits only pinned, published single-generation sources with complete
coverage and matching physical types/scales. Private output, overlays, missing
columns, residual predicates, explicit range/visibility requirements and
unsupported partition/retained contexts keep HASH execution. Segment output
requires one explicit ascending ORDER BY on the first stored field, NULLs first,
using the native exact integer/date order. The path is selected before Search
sort planning, so it also supports nullable fields without a HASH sort. Default scans
preserve insertion order and remain HASH reads. Sorted page
positions are never inferred to be physical row IDs. Existing output coercion,
batch sizing, cancellation and read checks remain active. A direct native
unknown-command/permission refusal can fall back before any segment output is
consumed; later failures or malformed/uncertain replies abort the read. The
independently discovered capabilities can be disabled with
`REDIS_ARROW_TYPED_FILTER=0` and `REDIS_ARROW_SEGMENT_PROJECT=0`.

## Matched wide results

Two fresh dedicated m7g.2xlarge Arm64 hosts use Redis Software 8.8.0 RAM with
active verified 4x QPF and PostgreSQL 18.7. The primary wide benchmark retains the
same deterministic source, SQL, driver options, resources and fresh-worker clock
from [the previous report](TYPED.md#matching-boundaries-and-provenance): startup,
imports, source schema read, connection, full typed Arrow fetch, IPC file output
and shutdown. Loading/validation stay outside timing. One warmup plus six
alternating measured exports per engine per host.

Both servers receive CPUs 0–3; clients receive 4–7 and 4 GiB. Software's container
is 16 GiB with one 4 GiB noeviction database; PostgreSQL is 8 GiB. Linux clients
and PostgreSQL share Software's network namespace. Redis uses verified TLS and
authenticated RESP3; local PostgreSQL is plaintext. Every trial verifies active
Software/QPF/6 Search workers/mnp routing/32 connections. Package and server
image digests are retained, with independent client image builds per host.

| Complete 100K × 105-column export, median seconds | Host A | Host B |
|---|---:|---:|
| Fresh main baseline after pull | 2.325 | 2.324 |
| Candidate | 2.258 | 2.276 |
| Same candidate binaries/data, new features disabled | 2.263 | 2.282 |
| PostgreSQL ADBC, candidate campaign | 1.330 | 1.342 |

The observed change against main is 2.9% / 2.1%; PostgreSQL remains about 1.70×
faster. The two new operators do not activate for the full wide query, and their
same-binary on/off difference is only 0.2–0.3%. The shared typed export was
refactored, but these results do not isolate the cause of the baseline difference
or establish statistical significance. Do not credit the segment/filter paths
with this full-scan change.

Baseline after pull: driver `05ba0ebcb2ce46d914dff59d658ded866a0ddf34`, module
`91af36704b257a981a408c501f4b9647f63d3645`. Measured candidate: driver
`c9c3ad1c` and module `c1717cc`. Full revisions, loaded binary hashes, source
hashes, packages, resources and every trial are retained in the result files.
The original pre-pull calibration (driver `06bd40d2`, module `598906e`) took
2.327/2.326 s versus PostgreSQL 1.342/1.336 s; it remains separately labeled.
Pre-pull driver `1bb56e4a`/`06d5b80a` attempts failed SQL activation/NULL-order
checks before timing, and have no candidate performance result.

Three final matched campaigns validate 84 complete wide exports (72 measured,
12 warmups); the pre-pull calibration adds 28, for **112 wide exports** total.
No timed primary export failed or was replayed. Same-binary controls disable
only `REDIS_ARROW_TYPED_FILTER` and `REDIS_ARROW_SEGMENT_PROJECT`; typed HASH
export remains enabled in both. Both full paths export 98 HASH pages, 25 wire
batches and 126,335,888 module IPC bytes. Untimed full-query module counters
still show 10.7 million requested HASH fields. The 105-column layout remains
outside segment coverage.

## Separate covered-column and filter diagnostics

| Execute/full-fetch diagnostic, median seconds | Host A | Host B |
|---|---:|---:|
| Covered ordered query, HASH control | 1.3344 | 1.3419 |
| Covered ordered query, automatic typed segment output | 0.07555 | 0.07565 |
| Filtered query, binary filter control | 0.41349 | 0.41595 |
| Filtered query, automatic typed filter output | 0.40961 | 0.40995 |

The covered query is `SELECT id,i32_0 FROM bench.wide ORDER BY date_0 NULLS FIRST`.
It returns all 100,000 rows, preserves the requested date order and validates
every projected value/multiplicity. The new path is **17.66× / 17.74× faster**
in this diagnostic. Module IPC falls from 14,484,664 to 2,420,336 bytes (83.3%).
The control uses 391 HASH pages; the segment path uses 38 typed page slices,
zero HASH pages and zero native HASH fields. It reads existing immutable pages;
there is no new cache population or projection load inside the timed read.

The filtered query is `SELECT id,i32_0 FROM bench.wide WHERE i32_0>=50000 AND ABS(i32_0)>0`.
It returns 50,001 rows with insertion order and exact types/values validated.
Both modes apply the same existing filters over the same winning HASHes, using
49 filter pages/13 wire batches. Typed output saves 0.94% / 1.44% elapsed time
and reduces module IPC from 6,860,232 to 6,760,264 bytes (1.46%). This small gain
has no statistical-significance claim and does not avoid the remaining HASH
lookups. Filtering and output share their retained row image.

Each diagnostic uses the same final binaries/data and one warmup plus six
reads per mode per host: **28 covered reads and 28 filtered reads**. Automatic
mode leaves the feature environment variable empty, proving `fastest` selects
it without a second opt-in; the controls set it to 0. The SQL integration suite
also verifies automatic, forced-on and disabled typed filters. Standard profile
retains its original defaults; explicit 0/1 diagnostic overrides remain.

The covered-column diagnostic uses explicit ascending date order with NULLs first,
one warmup plus six reads per mode, fresh
connections, the same full source for independent type/value/multiplicity checks,
and execute/full-fetch clocks. It excludes startup, connection and IPC file
output, and runs native Python outside the benchmark client's 4 GiB limit.
It must remain separate from the primary wide result and PostgreSQL comparison.

Local focused race/vet checks, package native/proxy registration checks and the
Rust projection regression pass. Software matrices verify widths
12/13/24/25/105/512, strict large integers, NULL/empty/actual NUL/0xff bytes,
legacy/overflow fallback, identity/wrong-type/kind refusal, dictionary slicing,
bounds, native HMGET ACL checks and segment key ACL denial/grant. Temporary
keys and ACL resources are removed. Local capability tests preserve all preceding
probe positions and exercise independent presence/truncation of the new commands.
A local inventory-length assertion was updated from 37 to 39 after the expanded
capability suite caught it; capability positions remained unchanged.

Both dedicated Software hosts passed the selected driver race suite and vet,
module race width regressions and all binary/typed/filter/segment protocol and
ACL matrices. Selection-specific skips and test names are in the evidence.
Native optional-command denial is checked with complete SQL value validation
for both typed HASH fallback and segment-to-HASH fallback. Source/binary hashes
are verified before teardown. Local focused race/vet and Rust/package checks
also pass.

Initial SQL activation checks correctly caught implicit insertion-order and
NULL-order routing problems; the final path requires explicit matching order
and is selected before Search sort planning. A controller dispatch briefly
selected a retiring pre-pull fixture and failed during loading with zero timed
exports; explicit stage roots and a collection barrier prevent that race.
The secondary filter collector initially used misspelled metric names after
validating its warmup result; only that secondary check and remaining ACL checks
were repeated. Completed primary and covered-column campaigns were retained.
See [setup/collector failures](results-ec2-segment-2026-12-15/preflight-failures.json).

Self-review covered SQL ordering/NULL/precision/defaults, immutable ownership,
ACL-before-access, worker/cursor/buffer lifetime, cancellation, optional-refusal
fallback and independent capability positions per REVIEW.md. This is agent
review, not human maintainer approval. No release or merge is performed here.

Run `python3 benchmarks/wide-transfer/arrow-postgresql/audit_segments.py` for the
three matched campaigns, same-binary controls and both secondary comparisons.
See [audited results](results-ec2-segment-2026-12-15/comparison-audit.json),
[host A evidence](results-ec2-segment-2026-12-15/wide-a-final-evidence.json),
[host B evidence](results-ec2-segment-2026-12-15/wide-b-final-evidence.json) and
[resource cleanup/cost](results-ec2-segment-2026-12-15/cleanup.json).
Both instances, their root volumes and owned network interfaces are verified
removed. The compute upper bound is $0.5983, excluding EBS/network/taxes.
Operational artifacts, infrastructure identifiers and credentials remain private.
