# Spec

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

**Where.** `executor.snapshotMetadataCount` (`go/snapshot_metadata_count.go`) runs in `driverAggregate` (`go/query.go`) before `parallelAggregate`, so it also covers tables below the parallel scan's 2,048-row floor.

**Statement shape.** Every one of these must hold, or the shortcut declines and the existing path runs:
- Every aggregate is `COUNT(*)`, with no `DISTINCT`, `FILTER`, `ORDER BY` or `WITHIN GROUP`. Several such calls and expressions over them, such as `COUNT(*)+1` or `HAVING COUNT(*)>1`, are evaluated by the caller as before.
- No `GROUP BY`, extra row inputs or outer aggregates.
- No predicate: `wherePlan.query == "*"`, with no original or residual predicate, no `none` and no exact keys.

**Table and scope.**
- `scalarCohortSource` must accept the table and scope. That means a Flex managed row-ID snapshot table read under the statement's own pin, with no write, partition, maintenance or operation scope, and no shared pin. It also rules out retained, GPU or plan-only execution, live, unmanaged, view, matview and derived tables, pending cleanup, and owned segments, and the descriptor must be valid.
- The descriptor has `SnapshotOverlay == false`, no `SnapshotSegments` and a non-negative `SnapshotRows`.

**Proof.**
- `validateSnapshotTable` runs again under the statement scope. It is a cache hit after planning. It confirms that the segment's directory `ZCARD` and its index's `num_docs` equal `SnapshotRows`, the index is fully indexed with no failures, and the prefix is exact.
- Then the statement pin is validated, as the exact directory scan does before returning.
- A failure of either is returned as the statement's error, not as a fallback.

**Result.**
- One group, with each `COUNT(*)` set to `SnapshotRows` as BIGINT.
- Diagnostics record phase `snapshot_metadata_count` and plan `{"kind": "snapshot_metadata_count", "rows": N, "segments": 1}`. No row HASH is read, and `processed_rows` stays 0.

**Unchanged.** Overlays, multi-segment and compacted histories, predicates, groups and other aggregates still run the exact scan, with newest-version and tombstone resolution. The RAM path, stored formats and publication are unchanged.
