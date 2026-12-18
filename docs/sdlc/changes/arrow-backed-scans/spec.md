# Specification

## Scan transport

`adbc.redis.scan_transport` is a statement option. `native` uses the standard
driver path and is the default. `arrow` sends eligible HASH payload reads
directly over the authenticated RESP3 connection to the module. Engines other
than the Redis ADBC driver retain their original transports.

- Managed reads keep pinned snapshot visibility, selected physical keys,
  row-ID and tombstone checks. The module returns raw positional fields in
  `ARROW.HMGET` IPC pages. Null and empty binary values remain distinct.
- Live and unmanaged reads keep existing source selection and validation.
  `ARROW.HGETALL` returns a complete image per selected key. An absent HASH
  contributes no row. The command routes one application key at a time.
- Module commands preserve native HASH command ACLs. Malformed IPC and
  unavailable module commands fail affected scans. The driver splits a
  managed read only after a direct response-budget refusal. It preserves the
  statement pin across each resulting slice.

## Database backend

Set `adbc.redis.backend=arrow` when creating the ADBC database to use
direct RESP3 for the entire connection. Managed, live, and unmanaged
tables use the Apache Arrow Redis module for eligible SQL HASH scans. The
driver also sends catalog, discovery, Redis Search, snapshot, transaction,
and write commands over its own RESP3 sockets. Those commands keep their
existing Redis data formats and publication semantics. They use RESP3
command replies rather than Arrow IPC.

The Arrow backend requires an authenticated single endpoint with Redis Search.
Redis Software and Redis Cloud RAM endpoints use the full Arrow package. Redis
Software Flex v2 with Search on disk uses the `arrowflex` package, which
advertises Flex HASH reads via `ARROW.INFO` alongside `ARROW.HMGET` and
`ARROW.HGETALL`. Older Flex packages advertise `ARROW.FLEX.INFO`.
The account must permit `COMMAND INFO` at connection setup and the module and
underlying HASH commands used by its SQL workloads. Redis OSS Cluster API
routing uses go-redis. Query plans can use Redis Search pushdown without fetching
HASH payloads. Shared snapshot read views use the direct RESP3 HASH path.

The default `adbc.redis.backend=auto` checks the required commands at
connection startup. When the module advertises `ARROW.INFO`, the driver checks
the report's protocol version, HASH IPC feature, and storage mode against the
endpoint's detected mode. It uses the reported HASH page row and request byte
limits within the existing client bounds. Optional RAM capabilities still
require their individual commands. Older packages and ACLs that refuse
`ARROW.INFO` use command-based discovery.

Read `adbc.redis.arrow_info` on an open connection for the module report. It
includes its version, supported storage mode, features and limits, with Redis
and Search versions when visible. The driver still verifies Search and Flex
from the endpoint. A missing Search version in the report leaves Search
discovery to that endpoint check.

The full Flex package also advertises HASH writes, compute, segments and the
Arrow Search bridge. Flex writes and Search retain their existing size and
index restrictions. The driver uses native HASH commands for rows that exceed
the module's IPC reply budget. The earlier Flex package serves HASH reads.
The driver uses go-redis when the required package or commands are absent, when
discovery is denied or unavailable, and for retained-result-only connections
and connections whose storage mode could not be determined. A transport failure
or cancellation during discovery fails the open. A connection keeps its selected
backend for its lifetime.

Set `adbc.redis.backend=native` to force go-redis, for example when comparing
backend performance. Set `adbc.redis.backend=arrow` to require the module and
fail if the Arrow backend is unavailable. Reading the database option returns
the requested setting, and reading the connection option returns `native` or
`arrow`. Native connections may still explicitly select
`adbc.redis.scan_transport=arrow` on an individual SELECT.

## Managed Arrow profiles

With `adbc.redis.backend=arrow`, the database option
`adbc.redis.arrow_profile` defaults to `fastest`. On capable Redis Software
RAM endpoints, new managed Arrow bulk loads publish bounded segment
projections alongside their snapshot. The driver chooses eligible numeric and
text fields from the schema, putting a date or integer field first for page
range pruning. Text that outgrows a compact dictionary can still use a
per-page dictionary within the value, page, and ingest memory limits. Fields
that exceed those limits remain available from their row HASH.

Set `adbc.redis.arrow_profile=standard` to use the previous automatic
read behavior and request any managed projection explicitly. A
`REDIS_ARROW_SEGMENT_PROJECTION` setting still selects exact columns and
remains available with either profile. Existing compatible projections
are available to eligible reads. For a single statement,
`adbc.redis.arrow_compute=false` disables automatic compute and segment
read optimizations.

## Managed module compute

The `fastest` profile selects eligible native joins, grouped reductions, and
HASH filters. Eligible grouped SUM joins with a positive uncorrelated integer
membership predicate automatically use V18 when the module advertises it and
the pinned RHS projection fits the existing limits. Neither
`REDIS_ARROW_FILTER_NATIVE_GROUP_MEMBERSHIP=1` nor
`REDIS_ARROW_NATIVE_GROUP_MEMBERSHIP=1` is required. Explicit `0` overrides still
disable the corresponding optimization, and unsupported inputs retain the
existing execution path. The [optimization audit](../fastest-proven-defaults/audit.md)
also covers automatic Decimal anchors/top-K, shared CTE rank neighbors,
whole-partition averages, positional filters and ordering, bounded dimension
planning, typed three-key joins, filtered-tail counts, native prefix predicates,
relation-local predicate pushdown and acknowledged failed-plan release. Existing
capability and eligibility checks apply to every path; diagnostic environment
switches are optional overrides. On a definite optional HASH filter refusal, the driver reads the
same pinned snapshot page and applies the SQL checks in the driver. Set
`adbc.redis.arrow_compute=true` to explicitly request the full module compute
path, including streaming typed HASH reads, alongside the Arrow database
backend or Arrow statement scan transport. It enables pipeline coalescing across
independent same-projection HASH reads under one snapshot pin and lets
eligible plans use `ARROW.HASHCOMPUTE` for these operations:

- Typed integer projections and conjunctions of integer comparisons and
  NULL tests.
- Partial `COUNT`, `SUM`, `AVG`, `MIN`, and `MAX` on an ungrouped
  managed scan. The driver merges widened integer states before SQL result
  conversion.
- A two-table inner integer equijoin with at most 256 rows on the right.
  The driver reads the bounded dimension and the module probes it with
  already-resolved managed fact pages. Duplicate dimension keys and
  unsupported shapes keep the ordinary SQL join path.

The driver retains snapshot visibility, planner eligibility and query
ordering. HASH compute checks expected row IDs, suppresses tombstones and
enforces native HASH permissions before working on inputs. It currently
covers managed integer inputs without legacy missing-value defaults. The
module returns positions with projected rows so the caller can validate
ordering and associate each row with its source key.

HASH IPC is now decoded directly from a length-limited RESP reply. The
driver still verifies END framing, the declared response length, and native
errors before reusing the socket. New statement counters are
`compute_pages`, `compute_input_rows`, and `compute_rows`.

## Measurement

Run the existing SF 0.1 suites on independent Redis Software hosts at
verified 4× QPF, and disable Redis aggregate pushdown for the module scan
measurements. Every accepted execution must record decoded Arrow pages and
pass the harness's independent result check. Store the actual module binary
digest alongside the driver patch digest. The first EC2 run used timed
diagnostics to verify page use. The statement metrics option lets later runs
collect byte counts and request/decode times without sampling or writing
diagnostics sidecars during timing. `wire_batches` counts flushed Arrow HASH
command groups, with up to eight commands per group and a 1 MiB request
budget. `columnar_pages` counts `ARROW.HMGET` IPC batches that eligible
projections and reductions consume directly without building intermediate SQL
rows.

See [intent](intent.md) and [implementation plan](plan.md).

## Benchmark query coverage

The RAM star-join planner may expand exact dimension key demand up to 4,096
terms for a large managed fact. Contiguous integer keys share a Search range.
The join still enforces exact matching, compound key correlation and duplicates.

A shared CTE can use weaker integer predicates in individual UNION ALL branches
when output types match across the set operation. The original consumer
predicates remain active. Conditions on an aggregate result stay after grouping.

Arrow module 0.7 exposes ARROW.HASHAGGREGATE for pinned managed scans with
bounded exact decimal arithmetic, conjunctive filters and partial scalar or
grouped reductions. The driver merges unscaled states at their bound scales
and uses its normal SQL result conversion. A module precision budget refusal
discards partial state and resumes through the usual driver aggregate.

For a shared UNION ALL CTE, dropping an unsupported conjunct leaves only the
remaining safe conjuncts. A disjunction still requires a safe predicate in
every arm. In TPC-DS Q4 this leaves a year restriction in each sales branch
while retaining the original channel and aggregate comparisons at each
consumer. The statement's Arrow metrics count accepted shared UNION pushes.

A driver that detects `ARROW.HASHAGGREGATE.BULK` can use up to 1,024 keys per
grouped compute page. Older modules use the existing page size. For a broad
filter over a single immutable generation, the driver can enumerate the exact
row directory and apply the original predicate in the module. Shared Arrow
scalar cohorts fetch up to 2,048 keys per pinned snapshot window. The statement
metrics attribute time to directory enumeration, request, IPC decode, merge,
and shared-scan evaluation.

Arrow 0.9 can filter immutable managed HASH pages after exact visibility
resolution, preserving row identity, ACL checks, and tombstones across all
keys. Exact integer tuple membership is a necessary join condition. The
driver retains the full SQL join and its duplicate and outer-row semantics
for this path. A separate grouped path accepts bounded, unique inner-star
lookups and merges partial COUNT, SUM, MIN, MAX, and AVG states in the
driver. Bounded or unsupported plans may use the ordinary executor.

Eligible parallel fact scans use 4,096-key windows for sparse filtering.
Each request stays within the module's 1,024-key limit, and the driver
pipelines the requests within its existing byte and page limits. The
snapshot still bounds every worker's row-ID range, and the driver splits
only a read explicitly refused by the reply byte limit.
