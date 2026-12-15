# Next Arrow module features to benchmark

Inspected module revision `d109dfbea6a12ff922a21add87cf27754fa74e1a` and driver
parent `3538ccb4` on 2026-12-14. These are source-backed development candidates,
not measured improvements or shipped features. Per AGENTS.md, a feature that
makes queries faster in a benchmark goes into `fastest` automatically.

## 1. Wide HASH projection without repeated field lookups

`src/hash_access.rs` caps direct HASH reads at `MAX_DIRECT_FIELDS = 12`, including the
managed row-ID witness.
`Reader::new` also requires the managed `__rowid` witness; wider requests use
native `HMGET` through `call_ext`. `Reader::visit` already verifies the authenticated
user's HMGET ACL and preserves native error behavior. Do not remove those checks.

Develop a bounded wide-projection reader that scans a managed HASH once and
fills the requested output slots, rather than repeatedly looking up many fields
inside a compact HASH. Select between field lookup and scan based on projection
width and actual HASH size/encoding. Return the same exact binary Arrow values,
NULL omissions and row-ID witness. Preserve request/reply limits, output order,
missing-row/WRONGTYPE errors, duplicate requested fields and native fallback. Do not extend the direct path
to application-owned rows without their separate ownership/visibility proofs.

This differs from merely raising the 12-field limit: more individual lookups can
retain the compact-HASH cost. Test 3/11/12/13/32/105 public projected fields against both
narrow and wider stored HASHes, default listpacks and hashtables, selective and
full scans, and NULL/binary/large-cell cases. Measure CPU, allocations, transferred
bytes and full query-to-final-fetch time, including the normal SQL residuals.
The previous HASH-layout experiment motivates this hypothesis; it did not
benchmark this reader and is not evidence of its speedup.

## 2. Guarded typed-columnar source ingestion

`src/hash_insert.rs` already implements schema-once HINSERT and conditional
HINSERT.IF, bounded to 128 rows/fields and 1 MiB. It reuses field strings, checks
collisions and ACLs, and propagates native HSET writes. `ARROW.INGEST` already
accepts Arrow IPC. A generic bulk/Arrow API is therefore not a new feature.

The missing experiment is an eligible typed route from the driver's original
Arrow arrays into the existing guarded, create-only source-insert contract,
avoiding Go row materialization and repeated string copies. A versioned typed
HINSERT variant could reuse existing source identity guards and outcome replies.
Keep supported integer/date/timestamp/string encodings exact; omit NULL fields,
distinguish empty strings, and reject ineligible/coercing inputs before mutation.
Use the existing native path for unsupported schemas before submission. Retain
ACL/OOM checks, replication/AOF, Search notifications and bounded execution.

Benchmark actual Bind/BindStream execution against current HINSERT and native
fastest transactions, with conversion included. The earlier Binary-IPC decoder
was slower because it re-encoded already materialized stored strings. This
proposal changes that upstream representation boundary; it does not assume that
binary transport alone is faster. Do not move managed writes outside their
existing lease, directory, import, publication and durable-outcome guards.

## 3. Filtered top-K for expressions not served by Search sorting

The current command inventory in `src/lib.rs` includes HASH filters/aggregates,
segment reductions, cached joins, witness postings and predicate-first reads.
There is no segment top-K command. Develop a bounded heap over visible,
filtered immutable segment rows, computing supported typed sort expressions
before returning row IDs and sort keys. Merge local candidates globally in the
driver, then fetch only the winning projected rows.

Target queries such as `ORDER BY revenue - cost DESC LIMIT 100`, where existing
Search sorting cannot directly supply the derived order. Built-in sortable-field
Search pushdown remains preferable when it already serves the query. Respect
newest-version/tombstone masks **before** local selection, NULL ordering,
comparison precision, duplicate handling, OFFSET and ties. Fall back for
unsupported expressions/collations. Do not prune partial aggregate groups before
their global sums are merged: local top-K groups can miss a global winner.

Benchmark selective and broad filters, small/large K, multiple pages/shards,
skew, duplicate sort keys and OFFSET. Compare complete results and final-fetch
time against the current driver, not only the heap kernel. Keep the module's
existing allocation and worker-budget limits.

Start with the wide HASH reader for SELECT acceleration, and the typed source
route for the ongoing COPY-like ingestion objective. Treat top-K as a separate
SQL execution feature with its own plan and visibility tests. No numerical
speedup is claimed for these candidates until their own Software/4× QPF A/B run.

Each new driver/module capability must be discovered independently and selected
by `fastest` automatically when eligible, with `standard` retaining its existing
strategy. Capability/version negotiation and exact semantic eligibility are
compatibility checks, not additional performance opt-ins.
