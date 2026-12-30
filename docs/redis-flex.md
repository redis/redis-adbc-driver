# Redis Flex

The driver supports Redis Flex v2 databases with Search on disk (Search on
Flex) through Flex mode, which runs managed tables with statement snapshots.
The driver detects Search on Flex when it connects, so no option is needed; see
[selecting the mode](#selecting-the-mode). Flex mode requires RESP3, plain
NUMERIC/TAG Search support and noeviction, and refuses some SQL operations; see
[capabilities and scope](#capabilities-and-scope). See the
[current implementation and validation](sdlc/changes/flex-snapshots/validation.md).

## Selecting the mode

`adbc.redis.flex` is a database option:

- `auto` (the default): each connection that initializes Search tries to create
  an empty, uniquely named `adbc:flex-probe:<uuid>` index with a SORTABLE
  NUMERIC field.
  - Search on Flex refuses it (`Disk index does not support SORTABLE fields`),
    so the connection uses Flex mode. At the shard's disk-index cap (see
    [capabilities and scope](#capabilities-and-scope)) it refuses every new index with
    `SEARCH_DISK_CREATION` instead. Only disk-index creation returns that
    code, so that reply selects Flex mode too
    ([#862](https://github.com/redis/redis-adbc-driver/issues/862)).
  - RAM Search accepts it, so the driver drops it and uses default mode.
  - Only a direct server reply decides. Another refusal keeps default mode for
    that connection. An unknown outcome, such as a transport error, fails the
    connection after one attempt to drop the index. The command is never
    resent.
  - A definitive result is kept for the database handle's later connections.
- `true`: Flex mode without detection, also on RAM databases.
- `false`: default mode without detection.

A connection's `GetOption("adbc.redis.flex")` returns the mode it uses, `true`
or `false`. HASH adoption, copy, check and live registration detect the mode
the same way.

Detection needs `FT.CREATE` and `FT.DROPINDEX`, and read access to the
`adbc:flex-probe:*` keys. The documented driver user's `~adbc:*` covers them. Before creating the index, the connection checks these permissions with
a no-writes Redis Function (`redis.acl_check_cmd`), which runs neither command
and writes nothing to the ACL log. A user without them, such as the documented
read-only user, gets default mode for that connection, with no ACL denial, and
nothing is kept. Default mode refuses tables created in Flex mode; the error
names the table and `adbc.redis.flex=true`, and says when detection was
inconclusive.

On Flex such a user must set `true` to read managed Flex tables, including
published foreign-index copies. Unmanaged application-index scans also need
Flex mode to select the cursor-free reader.

A Flex-mode connection first runs a
capability probe: it creates a plain index, writes, searches, reads and deletes
one HASH under `adbc:flex-probe:*` (`HSET`, `FT.SEARCH`, `HMGET`, `DEL`), and
drops the index. The same kind of no-writes check comes first. A user who may
not run the probe, such as the documented read-only user, gets Flex mode
without it, with no ACL denial, and reads Flex tables; its ACL still refuses
writes. When Search on disk refuses the probe's index with a direct
`SEARCH_DISK_CREATION` reply, the shard is at its disk-index cap and nothing
was created: the connection also opens in Flex mode without the probe, and
logs a warning, so it can still drop tables and reclaim indexes. Unmanaged
HASH adoption reports a skipped probe as a warning.

The probe detects Search's disk indexes (`search_on_bigstore` in the management
API), not Flex storage. A Flex v2 database whose Search keeps RAM indexes gets
default mode; that isn't tested. Older Flex builds are unsupported. See the
[change record](sdlc/changes/flex-auto-detect/spec.md).

## Statement-snapshot implementation

For managed tables, a value whose TAG would be cut inside a UTF-8 character
is stored in full in its HASH. The driver omits that column's TAG attribute
from the new physical index and evaluates its predicates against the HASH.
Existing segments remain readable by the same SQL queries. The native Search
issue still affects TAG postings on live and application-owned indexes.
[MOD-22185](https://redislabs.atlassian.net/browse/MOD-22185)

New driver-owned plain Flex TAG indexes omit `INDEXEMPTY`. Empty strings remain
in their authoritative HASH fields and remain distinct from NULL in SQL. The
managed directory reader evaluates empty, whitespace and other normalized TAG
predicates on the stored values; it does not depend on native empty-term
postings. NUMERIC row-ID membership and the full publication proofs remain
required. Normal RAM indexes and application-owned index capabilities retain
their existing policy.

This is a driver compatibility workaround for native empty-TAG compaction
behavior observed on Software 8.2.6-58 / Search 8.8.8, not a storage-engine fix.
Existing physical indexes are not rewritten when opened; an old index that
contains `INDEXEMPTY` retains that native risk. Historical backups and results
keep their original index settings. See the
[change record](sdlc/changes/flex-empty-tag-compat/validation.md) for actual
validation and limits, including the outstanding full-scale rerun.

Flex snapshot reads traverse exact immutable row-ID directories and retrieve
HASH values. Newest versions and tombstones are resolved before predicates,
sorting, aggregation and SQL limits. This applies to single-segment baselines
as well as overlays; the sorted Search candidate path is disabled. Filtering,
sorting and aggregation execute in the driver. Broad reads can therefore cost
more than the earlier Search-filtered reader; no performance parity is claimed.

Approximate `GetStatistics` row counts don't read every row ID: they count each
segment's rows with the same exact visibility queries (NUMERIC row-ID ranges
and the deletion marker) used on RAM databases, including after DML
([statistics](adbc-statistics.md)). DuckDB's ADBC scanner requests them for
every table reference while binding a query
([#627](https://github.com/redis/redis-adbc-driver/issues/627)). On Software
8.2.6-58, those counts matched the directories, while paging Search candidates
with SORTBY on the non-SORTABLE row ID re-sorted every remaining match per
page, so scans keep the exact directories. SORTABLE, WITHCURSOR, FT.ALTER and
FT.DROPINDEX DD were still rejected. See the
[change record](sdlc/changes/flex-statistics-search-counts/validation.md).

Eligible ungrouped COUNT/SUM/AVG/MIN/MAX scans can divide exact directory ranges
across the existing bounded [aggregate workers](worker-autotuning.md#exact-managed-directory-ranges).
The statement's pinned generation and full predicate are retained, including
newest-version/tombstone resolution before reduction. This uses no aggregate
cursor or SORTABLE field. Unsupported aggregate shapes retain their established
fallback, and no general throughput parity is implied. See the
[focused evidence](sdlc/changes/issue-551-directory-aggregates/validation.md).
With a Search filter, such a scan reads the filter's complete candidates
instead, when they fit the shared budget, exactly as the grouped aggregate
does (below): ClickBench Q2's `AdvEngineID <> 0` keeps 202,134 of 10M rows,
and each directory worker used to count it, be refused by its own
131,072-row budget, and read its whole range. Over the budget, the workers
read exact directory ranges without counting the filter again
([record](sdlc/changes/flex-scalar-aggregate-candidates/validation.md)).

Managed reads in Flex mode pipeline one `HMGET` per row HASH. The
[`FCALL_RO` batch reader](hash-batch-reads.md) stays refused there even with
`adbc.redis.hash_batch_reads=true`: on a Software Flex fixture it was slower
or no faster, both for rows held in the RAM tier and for rows read from
flash ([record](sdlc/changes/flex-hash-batch-measure/validation.md)).

In Flex mode, `adbc.redis.query_workers` and
`adbc.redis.query_worker_budget` default to 32 (the driver maximum) when they are not set
explicitly. Each parallel directory reader mostly waits on server replies here,
so the CPU-sized automatic start (one worker per client CPU) leaves the shard
underused. An explicit value, including `auto`, keeps its usual meaning.
Streamed snowflake joins read their fact and large dimensions, including
the largest table of a multi-table branch, through these exact-directory
readers. See the [change record](sdlc/changes/tpch-flex-read-path/validation.md).

A parallel join reader with a selective Flex filter fetches the filter's
complete Search candidates in one Search call per source, up to 524,288 rows
(64 MiB of keys); the reply's total is the complete count. A set within
that budget that fills at least two 256-row chunks is split by row ID across
the workers. Each worker still resolves newest-version visibility, fetches
its rows and checks the complete predicate on each one. A larger set reads
exact-directory ranges, after discarding the fetched keys, and other scans
keep the ordinary 131,072-row candidate budget. If Search's own result limit
refuses the fetch size, the reader counts first and then fetches that count.
That fetch visits every match, so a broad filter's refused fetch is costly:
12.8 s for TPC-H Q3's lineitem ship dates at SF1. The reader first counts
the filter in row-ID windows, as the grouped aggregate does (below), and
reads exact-directory ranges without the fetch once they prove the refusal.
A correlated subquery's streamed join skips the windows and fetches at once:
it runs for each distinct outer row, so the windows' cost would repeat. At
SF1 they made TPC-H Q2 5 s slower, across 460 runs
([record](sdlc/changes/flex-correlated-window-counts/validation.md)).
A streamed join's fact key demand may hold up to 4,096 keys with Flex (1,000
otherwise). After DML, a table's overlay filters are not pushed to Search, so
these candidate paths apply to single-segment published tables. A filtered
`SELECT` on such a table reads its complete candidates with or without ORDER BY
or LIMIT; it is no longer read as an overlay when it has neither
([#831](https://github.com/redis/redis-adbc-driver/issues/831)). An overlay
still reads its directories, but an uncorrelated `IN (SELECT …)` whose set has
no row free of NULLs makes any table's scan read nothing
([#829](https://github.com/redis/redis-adbc-driver/issues/829)). See the
[change record](sdlc/changes/tpch-flex-q7-q8/validation.md) and the
[single-fetch record](sdlc/changes/flex-search-union-cost/validation.md).

On Flex, each NUMERIC key-union term costs milliseconds per Search
evaluation, and the cost depends on the column: at SF1, about 2 ms for
`l_partkey`, 10 ms for `l_suppkey` and 137 ms for `o_custkey`, even for a
key that matches nothing. TPC-H Q7's 798-supplier demand takes about 8 s per
evaluation. A larger key demand can cost far more than reading the rows it
excludes, so the 4,096-key limit is unchanged
([measurements](sdlc/changes/flex-search-union-cost/validation.md#rejected-a-wider-flex-key-demand)).

One `FT.SEARCH` is evaluated by one Search worker. So a complete candidate
read whose key union has at least 512 terms runs as batches of 256 terms, 6
at a time. Each batch is an ordinary complete read with its own index proofs.
Their merged reply is exactly the single query's: count, keys, refusals and
errors. Only disjoint integer ranges on one field, in a query that is
otherwise an intersection, are split. A row matches at most one range, so it
is in exactly one batch. At SF1, a sparse 10,664-key `l_partkey` union (the
size of TPC-H Q9's demand) took 122 s as one query and 26 s as batches, and
Q9 went from 151 s to 47 s
([record](sdlc/changes/tpch-q9-flex-union-batches/validation.md)).

A streamed snowflake join prepares its dimensions one at a time and then
reads the fact. With Flex, it starts the fact's complete candidate read while
the last dimensions are still being read, once every dimension left is outer
or unfiltered with more than 1,000 stored rows: those usually add no key
demand. The join uses that read only if the fact's final query is the same
text, and otherwise reads the fact again; every row is still checked against
every dimension. TPC-H Q9's `l_partkey` union then runs during the supplier,
partsupp and orders reads. Checking that a fact predicate is safe for the
parallel readers is linear in its size; for Q9's 10,664-key demand it had
taken about a second of serial CPU. On a fresh EC2 Flex fixture, the two
took Q9 from 29.4 s to 25.3 s
([record](sdlc/changes/tpch-q9-snowflake-fact-read/validation.md)).

With Flex, an integer key demand is pushed as one range term per run of
consecutive keys: SSB's dates of one month are one `@lo_orderdate:[lo hi]`
term. A term costs about the same, point or range, almost whatever it
matches, so SSB Q1.1's 365 dates take 12 terms and 9 s instead of timing
out. A dimension with no filter of its own, in it or in its snowflake branch,
keeps the 1,000-key limit: its keys exclude only fact rows the join drops
anyway (SSB Q2.x's 2,556 dates). Supplier, customer and part keys are rarely
consecutive, and on the measured 1-shard Flex database each `lineorder` term
cost about 0.55 s, so 9 of 13 SSB SF1 queries still exceed the 60 s deadline
([record](sdlc/changes/flex-ssb-key-demand/validation.md)).

Driver-created Flex managed indexes also index each integer column a second
time as a TAG attribute, `__adbc_ktag_<column>`, on the same HASH field. The
mirror adds no field to the row HASHes and does not change the storage
protocol. A new index gets mirrors, in column order, only while it has at
most 90 attributes. On the one-shard Flex test database, HSETs into an index
slowed about tenfold between 98 and 108 attributes, and about nine
129-attribute indexes (a 64-column table of integers, all mirrored) hung the
shard ([#862](https://github.com/redis/redis-adbc-driver/issues/862)). So a
64-column table of integers mirrors its first 24 integer columns; the others
keep the NUMERIC union. A table with more than about 88 indexed columns has
no mirrors and is past that range anyway: declare `NOINDEX` on columns that
are never filtered or joined on. A streamed join's key demand on a mirrored column is pushed as one
TAG union of its exact keys, in the decimal text the driver writes. That text
also tells apart keys beyond 2^53, and every fetched row still passes the
complete predicate. At SF1 a TAG term on `l_orderkey` cost 34-47 µs, against
about 2.4 ms for a NUMERIC point term on the compacted index. So a large fact
accepts up to 262,144 demand keys: at most one per 8 fact rows, with the
expected candidates within the fact's shared candidate budget (200,000 keys
for `lineitem` at SF1). A large TAG union is read as disjoint batches of at
most 8,192 keys, each under 1 MiB, up to 8 MiB of query text. Within
Search's result limit, a union of 2,048 keys or more that would be fewer
batches than Search workers (6) is cut into up to 6 even batches of at least
1,024 keys each: at SF1, TPC-H Q7's 12,008-customer `orders` read took 0.35 s
as 6 batches instead of 0.9 s as one query, and Q7 0.6 s less. A read over
the limit keeps batches of 8,192 keys, or as many as the limit needs: Q9 took
0.5-0.7 s longer when its 10,664-part `lineitem` read was cut into 6
([record](sdlc/changes/flex-tag-union-batches/validation.md)). Demands whose keys
form runs averaging 16 or more, such as SSB's dates, stay NUMERIC ranges.
Indexes created by earlier drivers have no mirror and keep the NUMERIC union
and its limits. At SF1, TPC-H Q3 and Q10 went from warm-up timeouts to about
7.4 s and 6.4 s. The mirrors made the load 13% slower and were 7.6% of the
tables' Search disk bytes
([record](sdlc/changes/flex-q3-q10-tag-key-mirror/validation.md)).

The driver's other integer key unions on a mirrored column also use TAG terms
([#677](https://github.com/redis/redis-adbc-driver/issues/677)): literal IN
lists and OR-ed equalities, IN subqueries and semi-join index terms, semi-join
page probes, native join lookups, row IN terms and keyed semi-join batches.
With Flex their limits are unchanged: at most 1,000 values for a literal or
native union, 256-key probe pages. Native join lookups, page probes and keyed batches accept
integer keys beyond ±2^53 on a mirror, since its decimal text tells them apart.
New managed RAM indexes have the same mirrors and use them for the same unions,
except Flex's keyed semi-join batches and fact key demand, and on RAM a long
literal list or `IN` subquery may hold up to 16,384 keys
([rows and indexes](driver-reference.md#rows-and-indexes)). On the TPC-H SF 0.1 Flex
fixture, `l_orderkey IN (…)` took 0.14 s instead of 1.4 s with 100 keys, and
0.74 s instead of 10.5 s with 1,000. TPC-H Q19 took 0.16 s instead of 0.26 s,
Q21 2.8 s instead of 4.0 s, and Q4 and Q7 were unchanged
([record](sdlc/changes/flex-key-unions-tag-677/validation.md)).

Grouped exact aggregates use the partitioned aggregate with Flex: each
row-ID partition reads its exact directory range and checks the complete
predicate on each row, without Search tuples, compact probes or Search
visibility queries. Each partition combines its partial groups in memory
(at most 4,096) before its spill, so a few groups no longer cost one spilled
tuple per row; server-side aggregation stays off because it cannot be exact
on Flex ([record](sdlc/changes/flex-q1-partials/validation.md)). An eager join reads a large input (at least 65,536 rows)
through the same parallel readers, shared candidates or exact-directory
ranges, unless the query reads that input's presence tag. See the
[change record](sdlc/changes/flex-q1-q19/validation.md).

A grouped aggregate with a Search filter reads that filter's complete
candidates in 4,096-row chunks instead of the directory when they fit the
shared budget (524,288 rows, or half of a larger table's rows up to
1,000,000), as for TPC-DS Q44
([record](sdlc/changes/flex-aggregate-candidates/validation.md)).
Counting a broad filter whole costs about one Search worker's visit per
match: 21.5 s for TPC-H Q1's 5.9M lineitem rows at SF1. On tables of more
than 196,608 row IDs, the driver first counts the filter in 65,536-row-ID
windows, six at a time. A row has one row ID, so once the windows counted
exceed the budget, the complete set does too, and the aggregate reads the
directories without the complete count. A filter whose estimate after six
windows fits the budget, or that holds a union or gets a warning, is counted
whole, as before. Either way the rows read, their visibility and the results are the
same ([record](sdlc/changes/flex-aggregate-window-counts/validation.md)).

A large semi-join inner side (`EXISTS`, `IN`) is built whole, once, with
Flex. A plain inner read of one table reads disjoint 16,384-row-ID ranges
on parallel workers when its filter and select list use only columns,
literals and comparisons and at least two workers are free now; otherwise
it reads serially. Each range resolves newest versions and tombstones and
checks the complete predicate, and the builder visits the ranges in row-ID
order, as the serial read returns them. See the
[change record](sdlc/changes/flex-parallel-semijoin-build/validation.md).

Final plain indexes retain `SKIPINITIALSCAN`. After private row images are
complete, bounded guarded row-ID HSET notifications populate the fresh index.
Publication requires readiness, no indexing failures, exact prefix/cardinality
and a warning-free indexed-row count. Flex writers require FT.SEARCH permission
for this proof; the RAM write-only initial-scan fallback is unavailable.

A Search disk GC cycle that runs while a query is open on a Flex index merges
nothing, and no later cycle runs until enough new changes arrive. On a large
uncompacted index the proof holds its query open for tens of seconds. So for an
output of at least 1,000,000 rows the driver first waits, after readiness, for
`FT.INFO` to report one more completed GC cycle. The wait lasts at most 15
minutes and ends at least 2 minutes before the statement deadline. The driver
then rechecks readiness and runs the unchanged proof. A large Flex load returns
later, by up to one GC interval, and its table is compacted. See the
[change record](sdlc/changes/flex-proof-gc-809/spec.md).

Compaction creates its final index before copying complete images. If a populated
private output has lost its index, the driver retires that job and rebuilds fresh
output from retained immutable sources. It does not initial-scan Flex or replay
uncertain mutations. Row-ID allocation uses snapshot metadata copy-on-write and
supports positive signed 64-bit IDs, as on RAM. Flex uses exact directory entries
and HASH values for IDs beyond the precision of Search's numeric ranges.
DROP/replace and GC preserve pinned generations and
use registered reference-owned data, rather than legacy prefix deletion.
Managed physical prefixes remain immutable driver-owned namespaces; direct
application writes inside them are unsupported.

Search on Flex `FT.SEARCH ... INKEYS` misses a HASH whose own write indexed it
over 8 MiB ([#796](https://github.com/redis/redis-adbc-driver/issues/796)). Managed
rows written under an existing index, by an early Arrow append index or a
compaction copy, can be such HASHes; rows indexed by row-ID notification are not.
Managed Flex reads don't use INKEYS: exact directories and complete Search
candidates return these rows, and the document-count proofs count each once. A
second write to such a HASH leaves a duplicate document, which those proofs
refuse. So a Flex table's compaction copy batch interrupted after some of its
writes isn't copied again into the same output: the driver retires that output
and copies the retained sources into a fresh prefix and index. See the
[change record](sdlc/changes/flex-managed-large-hashes/intent.md).

Managed tables support general ALTER TABLE and named CREATE INDEX using the
[managed snapshot contract](snapshots.md). Rename and other definition-only
changes can share existing row and index segments. Column changes that require
conversion, field removal, or constraint validation rebuild from the pinned
rows. CREATE INDEX rebuilds when it adds a new Search attribute. The driver
builds a plain Search index for the new layout, verifies it, and publishes it
with the catalog change. Readers pinned to an older generation retain its
schema, rows and indexes. DROP INDEX removes the SQL name and keeps the
table's Search attributes. See the [managed DDL change record](sdlc/changes/flex-managed-ddl/intent.md).

Permanent managed materialized views support creation, refresh (including
`CONCURRENTLY` and `WITH NO DATA`), rename and drop. Refresh publishes a new
plain index and row generation together. Readers pinned before a refresh
retain the prior generation. See the [native validation follow-up](sdlc/changes/flex-native-followups/validation.md).

Managed foreign-index discovery and refresh use the same import contract on
Flex and RAM. The driver captures HASHes belonging to the application index,
including its filter and multiple prefixes, then publishes a private managed
copy. Capture uses bounded SCAN pages and singleton Search membership counts.
If Search returns a partial-result warning or the driver cannot verify an
INKEYS miss against the source index, the import stops and preserves any
previously published copy.
The original binary source key remains available as `__key` and Flex evaluates
its predicates against the copied HASH. Managed-copy HASH imports through
`redis-adbc adopt` share this provenance behavior. See the
[change record](sdlc/changes/flex-managed-foreign/intent.md).

Unmanaged registrations have the separate live-source contract below. Cloud
compatibility and current restart/failover coverage are outside this validation.

## Snapshot modes

| Mode | In Flex mode |
|---|---|
| [Statement snapshots](snapshots.md) on managed tables | Always on, as in default mode. |
| Connection-scoped [shared read snapshots](shared-read-snapshots.md) | Supported on managed tables, with the default mode's contract: acquire, reads of several tables and their metadata from one generation, DML and compaction on other connections while bound, lease renewal, expiry and release. A writer on another connection can also change the schema while the view is pinned. See the [validation](sdlc/changes/flex-shared-snapshot-775/validation.md) ([#775](https://github.com/redis/redis-adbc-driver/issues/775)). |
| [Unmanaged registrations](#unmanaged-application-tables) | No snapshot: reads are live. A bound shared view lists them but refuses SELECT on them, as in default mode. |
| [Live HASH tables](live-hash-tables.md) | No snapshot: reads and writes are live, as in default mode, and shared read views refuse them. See [live HASH tables](#live-hash-tables). |

## Unmanaged application tables

Flex mode also supports [unmanaged HASH tables](unmanaged-tables.md#redis-software-flex)
through existing application indexes, including unmanaged foreign discovery.
SCAN enumerates candidate keys; singleton FT.SEARCH INKEYS counts establish
application index membership, including FILTERs and multiple prefixes, before
HASH retrieval. Direct key lookups also check membership. Registration creates
or rebuilds no source index, and no managed row-ID directory is required.
After membership is verified, a known-key SQL read on a directly adopted
unmanaged table can fetch only the needed HASH fields. This also applies to
the read phase of `UPDATE` and `DELETE`. An all-NULL projected reply falls
back to a complete HASH read to distinguish missing fields from a vanished row.
Unmanaged Arrow creation and dedicated replacement build their membership index
with a `TAG` attribute on `__adbc_membership`, a field that no row has, since
Search on Flex refuses `NOINDEX`.

Search on Flex can miss indexed HASHes in `FT.SEARCH … INKEYS`, including
HASHes below 8 MiB ([MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916)).
After a zero count, `TYPE` can rule out a missing key or a non-HASH. For an
existing HASH, the driver checks a complete match-all key list from the same
application index without INKEYS. The index's FILTER and prefixes still govern
membership. The list must agree with the match-all count and be warning-free.
Per-page proofs for retained partitions and import capture allow up to 4,095
results. An ordinary SQL scan that needs a larger proof can read one complete
list and use it for the rest of the key enumeration. Source rows remain live and
already returned keys are skipped. Explicit byte-exact key predicates can also
check one complete list. Both paths request the match-all count plus one slot
in a single reply. If the index fits exactly at Search's configured result
limit, the driver checks a reply at that limit against the independent count.
Above the limit, a bounded match-all reply or a narrower query using an
indexed integer value can prove membership when Search returns the exact
requested key. A missing key in either reply leaves membership unresolved and
the statement errors. The integer value only selects the native query. Search
still applies the application index's FILTER and prefixes. The reply's memory
use grows with the number and size of returned keys. Literal predicates can
supply up to 512 terms and 1 MiB of key requests. The driver checks candidate
keys in batches of at most 128 and resolves all misses with one proof before
returning rows. This includes `IN`,
equality `ANY` with exact string arrays, `IS NOT DISTINCT FROM`, and
`OR` branches bounded by such predicates. A nonempty exact string array
can also bound `= ALL`. Negated `<> ANY`, `<> SOME`, and `<> ALL` and
their `IS FALSE` forms use the corresponding equality proof. The
driver still evaluates the original comparison, including NULL and
empty-array semantics. Key lookups can also use
unbounded text casts on `__key`, case-sensitive `LIKE`
patterns that decode to one byte-exact key, `IS TRUE` around a bounded
predicate, and negated inequality or distinctness that proves equality.
Equality and null-safe equality can also recover an exact key from a
text `||` expression with fixed, non-NULL text before or after `__key`.
This also applies to exact `LIKE` patterns and bounded array and
subquery membership, including within a row operand. The driver
checks the original predicate after verifying membership.
The same proof can extend through double negation, Boolean equality or
distinctness against literal `TRUE` or `FALSE`, and `IS FALSE`, `IS NOT TRUE`, or
`IS NOT FALSE` tests. When a test accepts NULL, the proof must account
for every key on which the operand could be NULL.
Two leading inclusive bounds with the same non-NULL byte-exact endpoint
also identify a single key, including equal-endpoint `BETWEEN` and
`BETWEEN SYMMETRIC` predicates.
Ordered row bounds can use the same proof when both bounds start with
the same exact `__key`. The remaining row fields still decide whether
that row matches. The matching endpoints can come from bounded scalar
or row-comparison subqueries if they resolve to the same non-NULL key.
`CASE` can use this path when every `WHEN` is bounded by exact keys and
the default is false or NULL. A simple `CASE __key` can use literal or
bound exact keys as its `WHEN` values. `COALESCE` can combine bounded
Boolean predicates with false or NULL defaults. The original expression
still determines which branches run and how NULL affects the result.
Positive uncorrelated membership
subqueries can supply exact keys from cached rows or a small, read-only
projection, including under `OR`. This also covers negated `NOT IN`
and tests that require `NOT IN` to be false. Scalar equality `ALL` and
negated inequality `ANY` over subqueries can use the same bounded
read and equality proof as their array counterparts.
Equality and null-safe equality can also take an exact key from a bounded
scalar subquery or a selected field of a row-comparison subquery. A
subquery with no rows supplies SQL NULL. Multiple rows leave evaluation
and any cardinality error to the original predicate.
Row-valued `IN` and equality `ANY` can
use a non-NULL byte-exact `__key` from any tuple position. The driver rechecks
the full tuple and accepts simple column or literal operands for this proof.
Literal row `IN` lists and row equality can also use a leading byte-exact
`__key` comparison, including null-safe equality.
A decorrelated `EXISTS` with one byte-exact
correlation to `__key` can use the keys of its bounded inner relation. The
driver can use up to 512 keys from already materialized rows or a bounded
managed snapshot. Reading more than 128 snapshot rows ahead of ordinary
evaluation requires a bounded projection that also supplies any filter,
with at most 1 MiB of projected values. For tuples, Redis reads for key
discovery use width-limited text and integer columns. Volatile projections,
computed LIMIT or OFFSET expressions, and complex predicates use ordinary
evaluation. A leading key guard can bound a
branch with extra filters when it is false outside the explicit keys.
The driver still evaluates the full predicate. SQL comparisons that ignore
CHAR padding use ordinary scan evaluation. Multiple documents for one HASH
establish membership once. If the driver cannot establish membership within
the proof bound, it returns an error. Positive INKEYS matches need no fallback.

Unmanaged INSERT refuses a row that would reach that bound, before sending it
(InvalidArgument). Unmanaged UPDATE refuses a change that would grow a HASH's
bound to 8 MiB or more (InvalidArgument), first with a read-only check of every
changed row before writing any, then again atomically as it writes each row. A
change that doesn't grow a HASH is applied without measuring it, so a HASH
already over 8 MiB still takes same-size and shrinking changes. When the
atomic size check runs out of its field budget, the driver measures the HASH
in bounded pages under WATCH. EXEC applies the change only if the source
HASH stayed unchanged throughout measurement. A watch conflict returns
SQLSTATE 40001. Application writes can still cross the size bound.

These rows remain live, without source snapshots or atomic multi-row writes.
Native source ACLs and the unmanaged operation exclusions still apply. Readers
need SCAN, FT.SEARCH and FT.INFO. TYPE can skip the membership proof for a
missing or non-HASH key. When the server denies the TYPE command, the driver
can still use the bounded Search proof. Their key deduplication memory grows with
source cardinality. See [current unmanaged validation](sdlc/changes/flex-unmanaged/validation.md)
and the [8 MiB INKEYS limit](sdlc/changes/flex-inkeys-hash-limit/validation.md).

## Live HASH tables

Flex mode supports [live HASH tables](live-hash-tables.md) with the default
mode's live contract: registration, SQL and Arrow creation, reads, writes,
MERGE, TRUNCATE, evolution, live schemas and `live_hash` partitions. Rows stay
live, without source snapshots.

Their driver-owned index is plain, like Flex mode's managed indexes: NUMERIC
and TAG attributes without SORTABLE, and TAGs without INDEXEMPTY. It also
omits PAYLOAD_FIELD, which Search on Flex refuses ("Unsupported argument for
Flex index"), so an application `__payload` field is an ordinary unindexed
field there. The registration records that its index is plain. A default-mode
connection refuses such a table, naming it and `adbc.redis.flex=true`, as it
refuses managed tables created in Flex mode.

A live read checks the full SQL predicate on every HASH it fetches. Flex uses
the scanned HASHes under the registered prefix because a negative INKEYS
result may omit a matching row. Live SQL and live HASH partition reads can
also use those HASHes when Search accounts for all reported indexing failures
as TAG failures on the driver's live index. The index definition must still
match the registration. Other indexing errors remain visible.
Live SQL INSERT, UPDATE, MERGE and Arrow append have no 8 MiB bound.
When a live SQL INSERT or an UPDATE that only sets HASH fields exceeds the
24 MiB function budget, Flex can use one native HSET under WATCH within the
64 MiB row packet budget. SQL INSERT checks every row's size before writing
any. Mixed live updates first use the shared Redis Function. If Flex directly
refuses a wide call at argument admission, the driver copies the watched row
to a short-lived same-slot HASH, applies both native changes there, and
publishes the result atomically while preserving the original key expiry.
The fallback needs temporary space for one copy of the HASH. A watched
conflict returns SQLSTATE 40001. Live Arrow writes keep their
24 MiB per-row function budget.

Each live table's index counts toward the shard's disk-index cap. See the
[change record](sdlc/changes/flex-live-tables/validation.md).

## Historical pre-snapshot implementation

The remainder records the pre-snapshot implementation and its dated evidence.
Its mutable-source consistency and indexing descriptions do not describe the
statement-snapshot implementation above. Historical measurements have not been
rerun or relabeled.

Implementation for [issue #322](https://github.com/redis/redis-adbc-driver/issues/322).
It was enabled with database option `adbc.redis.flex=true` together with the
usual `uri`; the default was the sortable-index / aggregate-cursor execution
mode. (The default is now detection; see [selecting the mode](#selecting-the-mode).)
RESP3 is required.
Explicit `true` also exercises the fallback on RAM databases.

```go
options := map[string]string{
    "uri": "rediss://<user>:<password>@<host>:<port>/0",
    "adbc.redis.flex": "true",
}
```

## Capabilities and scope

Before initializing driver metadata, Flex mode creates a uniquely named
probe index with plain NUMERIC row IDs and numeric columns (with their TAG key mirrors), and TAG strings with
SEPARATOR, CASESENSITIVE and INDEXEMPTY. It writes one temporary HASH, verifies
numeric filtering and HASH retrieval, and deletes both objects. Failed probes
fail the connection; no successful connection is advertised on an empty reply.
Probe creation, deletion and HASH read/write permissions are required in addition
to normal driver permissions. The default mode's legacy missing-index guard,
since removed, was not a positive Flex compatibility check; default-mode
connection success was never evidence of Flex support (see also #314).

Driver-owned tables use no SORTABLE or UNF fields. Numeric/TAG filtering remains
in Search, with existing SQL residual checks. TAG prefix, suffix and infix
queries are not pushed down: Search on Flex refuses them
(`SEARCH_FLEX_UNSUPPORTED_QUERY TAG prefix/suffix/infix queries are not
supported on Flex indexes`, Software 8.2.6-58), so `col LIKE 'abc%'` on an
indexed TAG column is checked on the rows the rest of the plan reads, and the
driver sends no prefix-expansion `FT.PROFILE` for it
([#840](https://github.com/redis/redis-adbc-driver/issues/840)). Projection loads authoritative
HASH values. Sorting, top-K, scalar and grouped aggregates run in the driver;
COUNT(*) is also kept off the aggregate-cursor path. No FT.AGGREGATE, WITHCURSOR
or FT.CURSOR is needed by this reader, including string-level checks. An
unfiltered, ungrouped `COUNT(*)` on a managed table reads no rows when its
pinned descriptor proves the count: one published segment without an overlay,
whose directory and index acquisition validated against the descriptor's row
count ([#743](https://github.com/redis/redis-adbc-driver/issues/743)). Overlays
(tombstones, superseded versions, appended or compacted histories), predicates
and other aggregates keep the exact row scan. `pg_stat_user_tables` counts a
managed table's `n_live_tup` the same way, without FT.AGGREGATE: such a segment
returns its validated row count, and an overlay merges its directories and skips
tombstones ([change record](sdlc/changes/pg-stat-user-tables-snapshots/spec.md)).
Every other table's `n_live_tup` is the rows its `SELECT count(*)` reads. For an
unmanaged table these are the SCAN candidates whose membership singleton INKEYS
counts confirm ([above](#unmanaged-application-tables)), each read from its
HASH, with that count's cost and permissions. A temporary table's are its
visible rows. A live table's are the HASHes directly under its prefix that a
SCAN returns, each read from its HASH
([change record](sdlc/changes/pg-stat-user-tables-flex-unmanaged/spec.md)).

The following scope and limits apply:

- Managed DDL applies to driver-owned tables created by SQL or Arrow
  ingestion, copied, or imported as managed copies. [Unmanaged registrations](#unmanaged-application-tables)
  and [live tables](live-hash-tables.md) have their own DDL rules.
- A single table rename with
  `adbc.redis.rename_rekey=true` uses the bounded Flex reader and copies HASH fields
  into a fresh physical generation, preserving pinned readers and the existing
  lease/recovery contract. Wide rows use the staged SQL row path described below.
  It does not use DUMP/RESTORE: rollback of restored Flex HASHes was reproduced to
  remove source Search memberships while source HASHes still existed.
- TRUNCATE switches to a fresh empty prefix/index and cleans canonical owned rows
  without DD. Unrelated keys remain intact; RESTART IDENTITY resets the row sequence.
- New managed indexes use SKIPINITIALSCAN on fresh driver-owned prefixes.
  Before publication, the driver populates any deferred index and verifies its
  prefix, cardinality and row coverage.
- Row IDs must be positive integers at most 2^53. This limit applies to hidden
  IDs, not user BIGINT/DECIMAL values, which retain their exact HASH values.
  Allocation beyond the limit fails atomically before advancing the sequence
  or writing rows, so existing rows remain readable. Writer ACLs require FCALL,
  GET and INCRBY on the metadata-slot keys. Other failed writes can leave gaps.
- One row is limited to 24 MiB of Redis Function keys and arguments, not the
  default 64 MiB ([#785](https://github.com/redis/redis-adbc-driver/issues/785)).
  On the Flex test database (1 GiB, 256 MiB in RAM), Redis refused a call when
  its keys and arguments plus the Lua heap already in use came to more than
  about 57.5 MiB ("keys and arguments would exceed Lua memory limit"). The
  heap can still hold the previous call's arguments: back-to-back 30 MiB calls
  were refused, while 28 MiB calls passed. So two calls at the ceiling must fit
  together. Managed SQL INSERT, UPDATE, and MERGE (including data-modifying
  CTEs), CREATE TABLE AS, ALTER TABLE and CREATE INDEX rewrites, and
  materialized-view creation and refresh can stage singleton images up to
  the normal 64 MiB packet bound in an expiring, off-index HASH. The bounded
  row-batch function checks the writer
  lease and publishes the image with RENAME and PERSIST. Arrow row batches,
  import output, unmanaged INSERT, live Arrow writes, and import journal pages
  retain the 24 MiB function budget. Eligible live SQL writes use the native
  path described above.
  [MOD-22441](https://redislabs.atlassian.net/browse/MOD-22441)
  A heap that other scripts fill can still make Redis refuse a smaller call;
  that refusal is a direct error and the input is not replayed.
- Unmanaged source HASHes over 8 MiB can be missed by Search on Flex's
  FT.SEARCH INKEYS. Reads fail rather than omit such a HASH, and unmanaged
  INSERT and UPDATE refuse a row that would reach or grow past 8 MiB
  ([unmanaged application tables](#unmanaged-application-tables),
  [#796](https://github.com/redis/redis-adbc-driver/issues/796)). Retained
  partition capture checks application-index sources the same way.
- A database's RAM bounds how many Search indexes it can hold. Search on disk
  reserves a write buffer for each index within 60% of RAM: 3 MB on the Flex
  test database, where 256 MiB of RAM fit about 51 indexes before creation
  failed with `SEARCH_DISK_CREATION Cannot create disk index: write-buffer
  budget exceeds Search disk maximum memory`. On one shard, (indexes + 1) ×
  3 MiB must fit in 60% of the RAM; empty indexes count. Every managed table
  generation, private output and connection probe has its own index, and
  superseded or dropped generations keep theirs until they are reclaimed, so
  size RAM for the peak count. The
  [Flex REDIS_URI suite](driver-reference.md#the-ordinary-suite-in-flex-mode)
  uses 512 MiB.
  - A connection's maintenance worker keeps reclaiming retired data, at its
    active cadence, while each step frees something, and a closing
    connection reclaims for up to 1 s more. So short-lived connections leave
    fewer retired indexes for a later connection. This doesn't keep a busy
    database below the cap: the suite still reached it at 256 MiB.
  - When Search directly refuses a private managed snapshot index for lack
    of write-buffer capacity, the driver allows up to eight reclamation
    steps within one second. A confirmed drop of a retired driver index
    permits one retry of `FT.CREATE`. SQL execution and Arrow input are
    never replayed. Current and pinned data stay protected.
  - If capacity remains unavailable, the refusal becomes SQLSTATE 53000
    (insufficient_resources). The message reports the `FT._LIST` count
    when available and points to dropping unused tables, running
    `redis-adbc sweep -apply`, or increasing database RAM.
  - At the cap, detection still selects Flex mode and `adbc.redis.flex=true`
    still opens (see [selecting the mode](#selecting-the-mode)), so a
    connection can still drop tables to free indexes.
- A scan's speed depends on whether the table's HASH values fit in the
  database's RAM for values. That limit (`max_ram_by_data_ratio` in shard
  `INFO`) grows with the database's data size, not with its RAM setting. A
  managed scan reads each row once. When the rows it reads exceed the limit,
  every row comes from flash on every scan, so the scan runs at the storage's
  read IOPS, and the reads also cause dirty evictions that write back to flash.
  On the Flex test fixture, a 196,608-row table (three 65,536-row partitions)
  missed RAM on every pass, with 256 MiB or 512 MiB of RAM. A test that reads
  it 8 times took 18–24 s when the table fitted and 33–45 s on fast local
  storage when it didn't. Under gp3-like limits (3,000 IOPS) it took 650 s,
  with no error or timeout from the driver or the server
  ([change record](sdlc/changes/flex-read-thrash-slowdown/spec.md)). Size
  RAM and storage for the rows a query reads, and expect a scan above the
  limit to slow down by an order of magnitude or more.
- No automatic migration of plain indexes to sortable indexes when server
  capabilities change. Plain-index metadata requires opting in on later opens.

DROP TABLE drops the index without DD and scans its permanently reserved prefix.
It deletes canonical positive numeric row keys whose HASH marker matches the key.
Adopted HASHes, non-row keys and unrelated prefixes are preserved. Cleanup is
bounded into pipelines; retry DROP after interruption to finish cleanup.

Retained partition execution carries Flex capabilities into the independent,
budgeted source-capture client. Capture uses bounded SCAN/HMGET batches and the
existing schema/cardinality checks; publication and replay retain their existing
limits, ACLs, expiry and cancellation contracts. Reader-only workers consume
published immutable output without Search probes or catalog writes. This does
not add source snapshot isolation. See the [follow-up validation](sdlc/changes/324-330-flex-followups/validation.md).

## Bounded reads and consistency

Each scan captures the allocated upper row-ID boundary and visits disjoint,
inclusive numeric ranges in ascending order. FT.SEARCH NOCONTENT requests at most
10,000 IDs, reduced by request width and any configured lower search cap. A full response or a mismatch
between total matches and returned IDs causes a split before anything from that
range is emitted. Singleton truncation, malformed replies, duplicate keys,
inconsistent markers, warnings and request failures abort the query. Responses
are decoded separately for RESP2 and RESP3. No growing offsets or retries of
already emitted ranges are used. Network failures terminate the reader; callers
may retry the entire SQL statement. Cancellation closes the reader without any
server aggregate cursor to clean up.

At most one range request and one HASH fetch batch are active per reader. The
pending split stack is bounded by the 53-bit ID domain. Fetched rows are sorted by
exact ID before delivery. HASH field size is not byte-bounded. ORDER BY without
LIMIT and some other SQL operators still materialize results; their memory grows
with input size. There is no new general external sort implementation in this
reader. Large sorts should be sized accordingly.

This is **not snapshot isolation**. Inserts allocated above the captured boundary
are excluded. Inserts allocated earlier but written/indexed later may appear or
be missed. Updates/deletes and Search visibility can change between ranges or
between Search and HASH retrieval. A row updated after its range was visited is
not revisited; a deleted HASH is skipped. On unchanged, fully indexed data,
ranges return every matching row once. Concurrent changes to row keys/markers
outside the driver are unsupported. Only primary reads are used, as before.

## Validated deployment and evidence

The pre-snapshot Flex mode was merged in [PR #323](https://github.com/redis/redis-adbc-driver/pull/323),
with retained replay, TRUNCATE, rename/rekey and bounded-page improvements merged
in [PR #331](https://github.com/redis/redis-adbc-driver/pull/331). The measurements
below were recorded on 2026-11-05; this documentation refresh does not rerun them.

The follow-up tested driver source `a121842` on Redis Software **8.2.6-25**,
Redis **8.8.0**, Search **8.8.8**, Linux aarch64, authenticated TLS/RESP3,
noeviction and verified active **4x QPF** (6 Search workers, mnp routing,
32 connections). The full Flex suite used three primary shards on one node,
16 GiB total / 4 GiB RAM. Warm comparisons used separate one-shard RAM/Flex
fixtures; Flex had 1 GiB total / 256 MiB RAM. Flash was a container directory.
Older Software 8.2.0-78 (Redis 8.6.2/Search 8.6.11) lacks plain NUMERIC and cannot
use this mode. These named builds do not establish compatibility for every
Software release or Cloud configuration.

| Validation at the follow-up checkpoint | Recorded outcome | Boundary |
|---|---|---|
| Full native ADBC on Software RAM | 565 passed, 0 failed, 8 skipped; 3 passing subtests | Default RAM regression coverage |
| Full native ADBC on three-shard Software Flex | 559 passed, 6 failed, 8 skipped; 3 passing subtests | Five ALTER cases and one CREATE INDEX case remain failures; no Flex-specific skips were added |
| Data-preserving Software Flex restart | All 25,000 old-reader and whole-query retry rows matched; operator completed in 2.895 s | Replaces the initial operator-timeout result as the later successful checkpoint |
| Planned Software Flex failover | Three nodes, three primaries and three replicas; all three former replicas promoted; all 25,000 rows matched; operator completed in 1.794 s | Docker nodes share one host; physical-host outages were not tested |
| Tiered/concurrent reads | 18 cases, 6.3 million validated rows; dataset exceeded the 256 MiB RAM tier; backing-store counters were positive | Host cache was not flushed and process block-read deltas were zero; physical cold-SSD amplification remains unproven |

See the [follow-up validation](sdlc/changes/324-330-flex-followups/validation.md)
and [sanitized failover evidence](../benchmarks/redis-flex/2026-11-05/followups/failover-validation.json).
An earlier attempt to add replicas to a database populated by the full suite
hit a Search assertion during replica loading. The successful fresh replicated
target does not resolve that server failure or validate every schema for HA.

The [original validation](sdlc/changes/322-flex-stopgap/validation.md) and
[original comparison](../benchmarks/redis-flex/2026-11-05/README.md) remain dated
baseline evidence, including their earlier failures. Initial worktree tests also
used RESP2; current supported connections and follow-up runs use RESP3.

For focused live checks from `go/`, use a disposable Software Flex fixture whose
active 4x QPF and policy have been verified:

```sh
source build/flex-test.env
go test -count=1 -p 1 -race -run '^TestFlex' -v .
```

`make test-flex-uri` runs the whole ordinary `REDIS_URI` suite in Flex mode on
that fixture and passes only with exactly its listed known failures. CI runs it
nightly and before each release; see
[the ordinary suite in Flex mode](driver-reference.md#the-ordinary-suite-in-flex-mode).

## Software Flex follow-up

In the latest matched warm comparison, the pre-snapshot Flex mode **averaged
6.9x RAM-default latency on Flex and 3.1x on RAM**. These are ratios
of the arithmetic means of seven per-workload median latencies. Individual
workloads vary. The [follow-up report](../benchmarks/redis-flex/2026-11-05/followups/README.md)
provides the formula, raw samples, before/after controls and resource limits.
The original schema comparison saved about 55% of index memory; that is not a
measurement of total server memory or flash allocation.

Larger pages reduced broad-query latency and increased some heap peaks. For wide
values, configure `adbc.redis.stream_batch_bytes` as well as row batching. The
measured 8 MiB Arrow budget reduced client heap but is not a total-query memory
limit. A streamed single-table `ORDER BY` that Search cannot sort spills sorted
runs to query-local files above an estimated 256 MiB of buffered rows and streams
their merge ([sort spill](sdlc/changes/sort-spill/spec.md), #654). Other sorts
(subqueries, joins, set operations, windows, DISTINCT) still materialize. A
streamed snowflake join whose retained dimension rows exceed its cap spills the
dimension that crosses it, and the fact, to hash partitions joined one at a time
([join spill](sdlc/changes/join-spill/spec.md), #654); other joins keep their
in-memory paths.

- The original stopgap skipped [ALTER TABLE #325](https://github.com/redis/redis-adbc-driver/issues/325)
  and [CREATE INDEX #326](https://github.com/redis/redis-adbc-driver/issues/326).
  Those results predate the managed DDL rebuild path.
- Cloud-only [#329](https://github.com/redis/redis-adbc-driver/issues/329) (closed
  2026-11-10, citing PR #323) was excluded from Software Flex work. An earlier disposable Cloud Pro target
  authenticated but rejected FT._LIST, so Cloud SQL was not established. Its
  database/subscription were removed; PR #331 created no Cloud resources.
- Physical-host outage behavior, cold physical-SSD amplification and general sort
  spilling remain outside the recorded evidence. No source snapshot isolation
  or automatic migration to sortable indexes is added.
