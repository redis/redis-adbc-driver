# Spec

2026-12-03; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

- **Retire, don't resume.** `snapshotCompactionStep`, in the `copy` phase,
  when the durable job has `copy_pending` and `snapshotCompactionRetiresIncomplete`
  holds (the worker's store is in Flex mode, or the job's source table has a
  plain index, which only Flex mode creates, so a default-mode connection's
  worker on a Flex database also retires), calls `finishSnapshotCompaction`
  (`compact_finish`) instead of copying. That marks
  the job's workspace as deleting and removes the job, with the same lease
  check as every other retirement. The output's directory, HASHes and index
  are private and reclaimed by the ordinary workspace reclamation. The
  compaction candidate stays queued, so the next step starts a new job with a
  new data ID, prefix and empty final index, and copies from the retained
  immutable sources.
- **Nothing is replayed.** No row is copied again into an existing output
  HASH. The uncertain-reply rule is unchanged: a lost copy reply is still
  resolved from the durable checkpoint.
- **Selective jobs.** The new job selects the same retained candidate, so a
  selective merge keeps its older prefix and winning tombstones in the fresh
  output.
- **Unchanged.** Default mode resumes the incomplete batch of a table without a
  plain index in place. The copy
  function, the checkpoint fence that keeps an incomplete batch out of the
  index phase, the index-phase count proof and storage protocol 17.
