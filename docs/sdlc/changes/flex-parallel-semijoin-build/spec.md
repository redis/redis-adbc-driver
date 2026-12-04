# Specification

2026-12-04 (base main `17573a06`); see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Where it applies

`visitSelectRows` streams a semi-join's whole build (`buildSemiJoin`), its only caller. Before it opens its serial cursor, `visitFlexParallelRows` (`go/semijoin_parallel_build.go`) may take the read. All of the following must hold, or the serial read runs unchanged:

- **Table and pin:** the table is a Flex snapshot table (`flexSnapshotTable`) and `parallelTableEligible` holds. That means a published, driver-owned managed table, read under a statement pin, with no private segments, and with a worker budget.
- **Plain read:** the scan has no Search filter (`query == "*"`, the Flex exact-directory read). It has none of these: a key set, an empty result, row-ID ranges, Flex candidates, a sort, a limit, late projection, a visibility filter, a live or unmanaged partition, or a streamed join.
- **Worker-safe expressions:** the predicate (the original, else the residual) and every select item satisfy `parallelPredicate`. That allows only column references, literals and comparisons, so nothing that keeps statement state is evaluated on several workers.
- **Size:** the table's row sequence spans at least two ranges, each 16,384 row IDs.
- **Free workers:** `tryAcquireBounded` grants at least two workers.

## Workers: `workerBudget.tryAcquireBounded`

`tryAcquireBounded` takes what `acquireBounded` would grant, but only from capacity that is free now:

- It never waits.
- It grants nothing while a request is queued, so it never passes that request.
- A grant of one is released at once, and the serial read runs.

A build evaluated inside a parallel reader of its own statement must not wait for capacity its caller holds, so it keeps the serial read.

## The read

- **Ranges.** Range *i* covers row IDs `[i·16384+1, (i+1)·16384]`. The last range is open-ended (`MaxInt64`), as partitioned aggregates read the tail.
- **Each range.** Each range is a copy of the scan request with only `ranges` set. It is read through `openScan`'s own exact-directory path, the same one the serial cursor uses, so each range resolves the newest version and tombstones before the complete predicate.
- **Assignment.** Workers take the next range from an atomic counter. Each worker evaluates its rows' select items in its own executor copy, with a fresh expression cache.
- **Order.** The caller visits the ranges in order, so the builder sees the serial read's rows in ascending row-ID order. `semiBuilder.add`'s distinct handling depends on that order.
- **Bounded buffering.** At most the grant plus 8 ranges are read or waiting to be visited. A visited range is released before its token returns. Only the build's projected columns are held; for Q4, that is `l_orderkey`.
- **Snapshot.** After the last range, the statement pin is validated. The serial read is unaffected.

## Errors and cancellation

- **Worker error.** The first worker error cancels the other workers and is returned.
- **Visitor error.** A visitor error cancels the workers and is returned.
- **Panic.** A worker panic is re-raised on the caller after all workers stop.
- **Cancellation.** The caller's cancellation, or a worker's failure seen while the caller waits, returns the pool's cause (`poolErr`).
- **Cleanup.** On every path the caller waits for all workers before it returns, and releases the grant. It never waits for a range that no worker took.
- **Unchanged.** As before, a failing whole build falls back to per-row runs, which report the original error.

Unchanged: the serial path, RAM and non-Flex mode (`flexSnapshotTable` is false), semi-join results (NULL keys, three-valued IN / NOT IN, duplicates), and every other reader.

## Tests

- **`TestWorkerBudgetTryAcquire` (unit):**
  - Grants are bounded by the ceiling, the partitions and the free capacity.
  - Nothing is granted while a request is queued; the queued request still gets its workers.
  - A released grant returns to zero active workers.
- **`TestFlexParallelWholeRead` (Flex integration, `adbc.redis.flex=true`, ranges scaled to 128 rows):**
  - **Fixture:** 3,000 rows, then published updates that change the predicate's outcome, NULLs, deletions, and 400 rows past the first sequence. At least two segments.
  - **Parallel cases:** five predicate and projection shapes each run exactly one parallel read and visit exactly `runSelect`'s rows, in its order.
  - **Serial cases:** an expression outside `parallelPredicate`, `IS NULL`, a one-worker budget and the default budget. Each stays serial with the same rows.
  - **Capacity held:** when the capacity is already held, the read stays serial.
  - **Visitor error:** an error at row 200 is returned, with zero active workers left.
  - **End to end:** Q4-shaped EXISTS and NOT EXISTS with NULL outer keys give the serial build's grouped result, through one parallel build.
