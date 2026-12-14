# Direct-read lease checks in the row-read pipeline: specification

Source/date/status: [intent](intent.md).

## Eligibility

`scanIter.nextPage` uses the pipelined read for a page of direct row-ID keys only when all hold:

- the store uses managed-table snapshots and the statement scope has its own pin (not a shared read view, whose terminal-loss handling stays in `sharedReadView.valid`);
- the table is a managed snapshot table (its prefix has a snapshot data ID), not live, and has no unmanaged reader;
- the scope is a read scope (not a writer or maintenance scope) and the read is not a strict partition read (`snapshotDirectReadKey`);
- the scan requests explicit fields, and the page would use the per-row HMGET reader rather than the batched FCALL_RO reader (`hashBatchEligible` is false).

Every other direct read keeps both standalone `checkKeys` calls.

## Protocol

1. Check the pin locally (`validLocal`: context and recorded heartbeat error). On failure send nothing.
2. Queue on the statement's execution transport, in this order: the pin's unchanged `valid` FCALL (`queueValid`, no retry), one HMGET per key of the newest segment with the existing field list, and a second unchanged `valid` FCALL. Execute once. The pipeline is not retried and nothing in it is resent.
3. Resolve in the order the standalone path would have failed:
   1. an error on the first check (mapped with `transportContextError` so a cancel or close keeps its cause);
   2. `validLocal` again;
   3. the first check's reply (expiry, or SQLSTATE 55000 for materialized-view readers);
   4. each HMGET reply, with the existing "failed to read rows" error;
   5. an error on the second check;
   6. a pipeline error that no command reply explains (a lost reply);
   7. the second check's reply;
   8. the existing row identity and tombstone checks, missing-row proofs and older segments, newest to oldest, through the same code as `fetchSnapshotVisible`.
   go-redis reports the first error by position, so the pipeline error never decides which command failed.
4. The second check proves the lease after the newest-segment read. If any key then needs a missing-row proof or an older segment, `nextPage` sends one more standalone check after the last read, as before.

## Behaviour differences

- The two checks move from the connection client to the execution transport. They use the same ACL user, hooks and arguments. Cancel or Close interrupts them like the row read; the statement then fails as uncertain without replay (`valid` does not write).
- The newest-segment HMGET pipeline becomes non-retryable. The execution pool already disables retries.
- A failed second check now returns before row identity checks, missing-row proofs or older-segment reads. Before, those ran first and the standalone check then failed. Either way the statement fails and returns no rows.
- On the OSS Cluster API, all commands share the `{meta}` slot. If that slot is migrating, an ASK reply requeues the redirected command after the batch, so the second check could run before a redirected read. The final statement check still runs after every read. The existing metadata/pin pipeline has the same exposure.

## Acceptance

- Unit tests prove the single batch shape and argument identity, zero standalone checks on a single-segment hit, the error precedence above, no retry or second batch after a lost reply, nothing sent after local loss, the older-segment and missing-row path, cancellation mapping and that ineligible paths send their original commands.
- Existing lease, missing-row, unmanaged point, batched-read, execution-pool and timeout tests pass unchanged.
- The Software default and snapshot suites pass on a verified 4x QPF fixture.
- The stage profile shows 9 round trips for a single-segment hit, and an ABBA comparison against `51afd10e` on the Linux network-namespace route reports medians and p95 for every case, with all results fetched and checked.

Review: pending; no PR opened.
