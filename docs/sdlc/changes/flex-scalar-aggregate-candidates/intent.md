# Intent

Requested 2026-12-09 (UTC) by the coordinating session of the ClickBench
10M-row Flex pilot, for the user: investigate and, if sound, fix the plan
choice of ClickBench Q2 on Redis Software Flex. Base: main `177990fe`. See
[spec](spec.md), [plan](plan.md), [validation](validation.md).

Problem, from the pilot (Redis Software 8.2.6-58, Flex v2 with Search on
disk, 1 shard, 64 GiB with 8 GiB RAM, verified 4x QPF, c8gd.metal-48xl,
2026-12-09; its records are in the not yet committed
`benchmarks/clickbench/software-flex-c8gd-pilot-10m-2026-12-09/` of branch
`claude/clickbench-settings-e9c1e0`):
- **Q2 timed out.** `SELECT COUNT(*) FROM hits WHERE AdvEngineID <> 0` ran
  the parallel ungrouped aggregate over exact directory ranges (phase
  `parallel_aggregate`) and reached the 300 s deadline after 2,130,460 of
  the 10M rows, with 2,137,888 HMGETs: about 7,000 rows/s, one command per
  row, mostly read from flash.
- **Q8 has the same filter and finished.** `SELECT AdvEngineID, COUNT(*) …
  WHERE AdvEngineID <> 0 GROUP BY AdvEngineID ORDER BY COUNT(*) DESC` ran the
  partitioned aggregate with the filter's complete Search candidates
  (`complete_flex_candidates`, 50 chunks) and read only the 202,134 matching
  rows: 3.4 s hot.
- **Why they differ.** Since
  [the grouped aggregate's candidates](../flex-aggregate-candidates/spec.md)
  (2026-11-29), the partitioned aggregate reads a filter's complete
  candidates when they fit the shared budget (1,000,000 rows for a 10M-row
  table). That record left ungrouped aggregates out. Their workers each
  discover the candidates themselves, under a worker's 131,072-row budget
  (`flexScanCandidates`), and keep their own range of them. Q2's 202,134
  candidates are over it, so every one of the 32 workers counted the filter,
  was refused and read its whole directory range.

Outcome wanted:
- With Flex, an eligible ungrouped aggregate whose filter's complete
  candidates fit the shared budget reads them once and divides them among its
  workers, as the grouped aggregate does: newest-version visibility, the
  complete predicate checked on every fetched row, exact results.
- Otherwise it keeps the exact directory ranges.

Scope:
- `go/parallel_aggregate.go`, a doc comment in `go/partitioned_aggregate.go`,
  a new integration test, the Flex and worker documentation and this record.
- Not changed: candidate budgets, the candidate scan, visibility, storage,
  indexes, RAM databases, grouped aggregates, and the full scans of Q3–Q7
  (no filter), which read every row by definition.
- Not claimed: a ClickBench result or timing for Q2 at 10M rows with this
  change; it was not rerun (see [validation](validation.md)).
