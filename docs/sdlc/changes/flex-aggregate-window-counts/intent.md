# Intent

Requested 2026-12-04 (UTC) by the coordinating session of the TPC-H SF1 Flex
rerun, for the user: make TPC-H Q1 finish under the 60 s statement deadline
on Redis Software Flex, or show exactly what stops it. Base: main `17573a06`.
Issue: [#636](https://github.com/redis/redis-adbc-driver/issues/636). See
[spec](spec.md), [plan](plan.md), [validation](validation.md).

Extended the same day at the user's request ("apply the window proof to the
join readers too"): the parallel join readers of TPC-H Q3 and Q10.

Problem:
- **Q1 times out on Flex.** On the EC2 Flex host, main read 2.5–5.9M of
  lineitem's 6,001,215 rows before the deadline, with one command per row.
- **About 21.5 s of it reads nothing.** The partitioned aggregate first
  counts its filter's complete Search candidates (one `FT.SEARCH … LIMIT 0 0`),
  to choose between reading those candidates and reading every row's exact
  directory. One Search worker evaluates that count by visiting every match:
  21.46 s for Q1's 5,916,591 matches. The shared budget (1,000,000 rows for
  lineitem) then refuses it, and the partitions read the directories, as they
  would have without the count.
- **The count is a regression for Q1.** It came with
  [#739](https://github.com/redis/redis-adbc-driver/pull/739) (2026-11-29),
  which reads a small filter's candidates instead of the directory (TPC-DS
  Q44). Before it, warm SF1 Flex Q1 took 31.4–38.0 s
  ([2026-11-25](../flex-q1-partials/validation.md), another host).
- **The rest is one row read per command on one shard.** Every managed row is
  in the `{meta}` slot, so on one shard, whose main thread was at 100% during
  the reads (about 100,000–126,000 rows/s). The client used about 3.3 of its 4
  CPUs and was not throttled; NVMe reads waited at most 0.2 ms.
- **The join readers waste a fetch the same way.** A parallel join reader
  (`flexReaderPlan`) fetches its filter's complete candidates in one
  `FT.SEARCH`, up to the shared budget, and discards them when the set is
  over it. On the same host, the shard's slowlog showed lineitem's discarded
  fetch at 12.81 s in Q3 and 6.25 s in Q10.

Why one command per row, and what the snapshot rules forbid:
- With Flex, partitions read exact row-ID directories and check the complete
  predicate on each row HASH they read. There are no Search tuples, server
  reducers or sorted candidates in Flex mode ([Flex](../../../redis-flex.md)).
- Server reducers and ordered scans need proven immutable per-segment masks,
  including tombstones, and newest versions and tombstones must be resolved
  before predicates and aggregates. Flex mode establishes neither proof, so
  aggregating in Search (`FT.AGGREGATE`) would not be safe here, and is not
  attempted.
- What can be cut safely is the wasted count, and the command count of the
  row reads (the parked row-batch read: one `FCALL_RO` per 64 row reads,
  measured here and not included). Neither changes which rows are read or
  how they are resolved.

Outcome wanted:
- On Flex, a filter that is far over the shared budget is refused after
  counting a few row-ID windows of it, not all of it, in the partitioned
  aggregate and in the parallel join readers. The rows read, their
  visibility and the results are unchanged.
- A filter within the budget, or any query the windows cannot judge, keeps
  the existing exact count.

Scope:
- `go/flex_window_counts.go` (new), `go/partitioned_aggregate.go`,
  `go/join_star_candidates.go`, `go/execution_diagnostics.go`, the OLAP
  harness's diagnostics allowlist, tests and records.
- The parked row-batch read is not included: with the windows, it made Q1
  slower on this host (49.2 s against 41.2 s at the median), although it sent
  2% of the commands ([validation](validation.md)).
- Not changed: what is read, visibility, plans' row sources, storage,
  indexes, RAM databases, and the join order's own filter counts.
- Not claimed: PostgreSQL parity, or Q1 timings on any other host or route.
