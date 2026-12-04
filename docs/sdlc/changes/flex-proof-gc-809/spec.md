# Spec

2026-12-04; see [intent](intent.md), [plan](plan.md), [validation](validation.md). Measured on Redis Software 8.2.6-58 with Redis 8.8.0 Flex (bigstore v2, Search on disk, RediSearch 8.8.8) and the default disk GC settings. Other versions were not checked.

## Finding

**A disk GC cycle that runs while a query is open on the index merges nothing.**
- Each Flex index has its own disk store. A GC cycle runs a manual compaction of each of its column families.
- When a query holds a snapshot of that store, the compaction keeps every entry: input and output record counts are equal, and the store's log reports the snapshot's sequence number.
- The cycle still counts as completed (`gc_stats.total_cycles` goes up). The server starts no later cycle until enough new changes arrive, so a table that nothing writes to stays uncompacted.

**The driver's proof is such a query.** The end-of-publication proof (`FT.SEARCH <index> "@__rowid:[1 +inf]" LIMIT 0 0 TIMEOUT 0 DIALECT 2`) holds its snapshot for its whole run: about 9 s for 1.5M rows and 41 s for 6.0M rows on an uncompacted index. See [validation](validation.md):
- With proofs forced to cover the first cycle of `orders`, that cycle merged nothing and no later cycle came.
- On two of six main loads of `lineitem` on other hosts, the first cycle's compactions held a snapshot from the moment population ended, when the proof starts, and merged nothing.
- Where the cycle ended before population did, it merged most entries, and a second cycle followed on its own.

**Timing decides.** The first cycle came 6.0–8.4 minutes after `FT.CREATE`, and SF1 `lineitem` population ended about 8.4 minutes after it. Later cycles came about 10 minutes after the previous one, when there were changes. So the stuck state is a race that main loses on some loads.

## Contract

When a Flex connection publishes a fresh private final index of at least 1,000,000 rows (`validateSnapshotTables`):
1. The readiness checks are unchanged: not indexing, 100%, `num_docs` equal to the directory count, no failures, the same prefix.
2. After readiness, the driver polls `FT.INFO` once a second until `gc_stats.total_cycles` exceeds its value at readiness. The private index has no other reader before publication, so that cycle runs with no query open on it.
3. It then rechecks readiness and runs the unchanged exact proof, which still decides publication.

Bounds and outcomes:
- The wait is at most 15 minutes, and ends at least 2 minutes before the statement deadline. Reaching either bound is not an error: the proof runs as before.
- Cancellation returns the context error. Any other `FT.INFO` outcome ends the wait, and the readiness loop classifies it as before. Nothing is resent.
- No wait when the connection is not in Flex mode, the index is smaller, or `FT.INFO` has no `gc_stats`.
- Every publication that validates fresh final indexes there gets the wait: SQL DML, Arrow ingestion, imports, temporary tables, background compaction and the preparation of a retained operation. The row count is the fresh output's own directory, so DML that writes a small segment of a large table does not wait.
- Retained-operation revalidation after takeover (`validatePreparedOperation`) is unchanged.
- The statement's pin heartbeat keeps renewing the pin and workspace leases during the wait, as during population. Nothing is published until the proof passes.

Cost:
- A large Flex load returns later, by up to one GC interval. On the measured fresh SF1 load, `lineitem` took 79 s longer (its first cycle came 2 minutes after population ended), and `orders` took 413 s longer. The proof itself is faster on the compacted index (18.9 s against 40.6 s, and 5.2 s against 9.1 s), and reads of the published table start compacted.
- The statement keeps its writer admission and pin for that long, as it already does through population. Writers that share that admission (the same table, or the database for catalog writers) wait longer.
- Background compaction of a large Flex table holds its job, and the source segments it pins, for that long too. Writers wait for it only at the existing admission limit.

## Harness gate unchanged

#809 suggested that the [compaction gate](../../../../benchmarks/olap-release/README.md#flex-index-compaction-gate) stop early on an index that has had a cycle and still shows `disk_num_keys == num_docs`. The measurements don't support that:
- On one of the six query hosts ([q5](validation.md#six-query-hosts-the-same-race-on-main)) the no-merge first cycle started while population was still running, and about 49,000 documents were indexed after it started, more than the clean threshold of 10,000. A later cycle may then come on its own.
- In #805 and in the forced-overlap run, population had ended before the cycle, and none came.
- `FT.INFO` looks the same in both cases, so stopping early could refuse an index that would compact within the gate's 15 minutes.

The gate keeps its bounded wait and its refusal, which names the full fields and records the cycle count.

## Not established

- TPC-DS `inventory` (11,745,000 rows) was not loaded: its source was not on the measured host.
- Other Software, Redis or Search versions, more shards, and Redis Cloud.
- A wait that reaches a bound leaves the proof unordered, as on main. That happens only if no cycle completes within 15 minutes, or within the deadline reserve, which these measurements never showed.
