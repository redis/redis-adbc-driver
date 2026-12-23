# Managed write undo verification

Verified on 2026-12-23 against the change based on `6c58fb6f`.

- The Go unit suite passed with Redis integration endpoints unset.
- Redis Software 8.8 RAM with three shards and verified active 4x QPF passed
  the undo, independent-publication, selective-compaction, and shared-read
  snapshot selections under the Go race detector.
- Redis Software 8.8 Flex v2 with Search on disk and verified active 4x QPF
  passed the full undo integration selection.
- Redis Software 8.8 with the Cluster API, three shards, and verified active
  4x QPF passed the full undo selection and the retained-operation SQL and
  exclusive-owner regressions.
- The versioned C shared library built with the repository Makefile. A Python
  ADBC smoke test on the verified Flex fixture committed an update with undo
  retention, read the changed value, undid the commit by handle, and read the
  original value.
- `git diff --check` and the checked-in Redis function inventory check passed.

The focused tests exercise stale handles after a later write and drop/recreate,
pin expiry and consumption, a reader pinned across undo, Arrow append, GC,
compaction, and same-table versus unrelated racing publications.

See the [specification](spec.md) and [implementation plan](plan.md).

## Automatic retention follow-up

- Verified automatic and explicit undo on Redis Software 8.8 RAM, Flex, and
  Cluster API with active 4x QPF. Focused selections ran under the race detector
  on all three configurations.
- Verified that ordinary SQL and Arrow append expose handles, a rebased append
  restores its actual predecessor, supersession and drop release metadata
  references, and 20 tracked tables leave catalog pin capacity available.
- The concurrent publication tests verified that a later same-table write
  causes a conflict and a different-table write survives undo.
- The Go unit suite, vet, and versioned C shared-library build passed. A Python ADBC
  smoke test used an ordinary cursor UPDATE, retrieved its handle, and verified
  the pre-write value after undo.
- The broad RAM snapshot run exposed two stream-reclamation assertions and
  one query I/O assertion that included acquisition-time GC. The revised
  checks independently verify catalog reclamation, descriptor retention and
  reclamation, and query I/O. All three passed on the focused RAM rerun.

## SQL procedure follow-up

- The SQL-only tests passed on Redis Software 8.8 RAM under the race detector
  and on Flex v2. Both fixtures verified active 4x QPF.
- Tested session-local handle retrieval with `SHOW` and `current_setting`, a
  bound text parameter, cross-connection restore, and SQLSTATE `40001` for stale
  or consumed automatic handles. The transaction compatibility regression
  passed in the RAM selection.
- The Python ADBC smoke test used SQL alone across two connections to Redis
  Software with the Cluster API and verified active 4x QPF. It rejected the
  stale bound handle and restored the value using the latest bound handle.
- The Go unit suite, vet, Redis function inventory check, and versioned shared
  library build passed.

## RETURNING follow-up

- On Redis Software 8.8 RAM with verified active 4x QPF, race-enabled tests
  passed for `RETURNING` and undo. They covered INSERT, UPDATE, DELETE, MERGE,
  repeated handles across affected rows, empty results, expression failure,
  disallowed contexts, and stale-write rejection.
- On Redis Software Flex v2 with verified active 4x QPF, the focused
  `RETURNING` undo integration tests passed.
- A Python ADBC smoke test on the Cluster API with verified active 4x QPF
  fetched the handles directly from SQL, rejected a stale handle, and
  restored the prior value using the latest returned handle.
- The Go unit suite and versioned shared-library build passed.

## Single-write SQL block follow-up

- Redis Software 8.8 RAM, Flex v2, and Cluster API passed the single-write
  rollback tests with verified active 4x QPF. RAM and Cluster API also
  ran the focused selections under the race detector.
- Verified same-table stale conflicts, unrelated writes, repeated BEGIN,
  rollback chaining, second-write refusal, named catalogs, no-op and
  refused writes, and rollback after an unknown publication outcome.
- The Python ADBC smoke test used plain SQL on Redis Software Cluster API.
  A peer observed the write before rollback, then changed the same table
  in a separate case. The stale rollback returned SQLSTATE `40001`.
- The Go unit suite, vet, Redis function inventory check, and shared-library
  build passed.

## Same-table SQL block follow-up

- The original two-UPDATE transfer restored both balances in one rollback.
  Tests also verified a conflicting write between the updates, a racing
  publication, an intervening compaction, and an unknown continuation
  outcome both before and after publication.
- Focused integration tests passed on Redis Software Flex and Cluster API
  with verified active 4x QPF. The Python ADBC smoke test on the Cluster API
  verified both restored balances, visibility between updates, and a stale
  rollback returning SQLSTATE `40001`.
- The focused RAM tests passed under the race detector with verified active
  4x QPF. The Go unit suite, vet, function inventory check, and shared
  library build passed.


## Private same-table SQL block follow-up

- A second connection saw both original balances after each staged update and
  both new balances after commit. An unrelated table write survived the commit.
- Same-table writes between updates, after both updates, and at the publication
  fence returned SQLSTATE `40001`. The competing commit was preserved.
- A rollback, SQL error, and connection close discarded private changes. A
  committed block exposed one undo handle that restored both original balances.
- Focused integration passed on Redis Software 8.8 RAM, Flex v2, and the
  Cluster API with verified active 4x QPF. RAM and Cluster API ran under
  the race detector.
- The Go unit suite, vet, Redis function inventory check, and diff checks passed.
