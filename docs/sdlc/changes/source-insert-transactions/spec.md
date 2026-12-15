# Contract

See [intent](intent.md) and [plan](plan.md).

The existing `fastest` profile (default) enables this optimization automatically;
`standard` keeps the previous pipeline strategy. No new opt-in is added.
After packed source ingestion declines a batch, retain the existing conversion,
ownership, replacement, membership and cancellation checks. Within each bounded
128-row/1-MiB native batch, select TxPipeline only for two or more keys whose
effective nonempty Redis hash tag is identical. Redis's first brace pair determines
tagging: an empty first pair or missing closing brace is ineligible. This proves
one-slot routing on either a Software database proxy or Cluster API endpoint.
Do not repartition, reorder, retry, or silently fall back after submitting a
transaction. Untagged/mixed-tag keys and singleton batches retain Pipeline.

Keep each row's guarded FCALL and NoRetry marker. Count every positive submitted
acknowledgment, report the first row failure, and stop before another batch on
any error. Unknown replies still yield lower-bound counts; command errors do not
roll back successful commands. A rejected or lost transaction is not permission
to resubmit. Native go-redis can send MULTI and queued commands together; a MULTI
ACL refusal can therefore leave application writes applied with unknown counts.
The direct transport admits MULTI first. Neither path promises no mutation on an
uncertain/refused transaction or statement-level rollback. Existing deployment
ACLs must allow MULTI/EXEC for the newly eligible native source batches.

Do not wrap already packed ARROW.HINSERT or managed row functions. No module
changes or new public option are required. Benchmark actual ADBC ExecuteUpdate
using an identical bound Arrow fixture, client topology, indexes, resource limits
and server durability in each parent/candidate pair. Validate all stored fields
outside timing; keep all samples and warmups. Include untagged and persistence-off
controls, and label any regression rather than generalizing the durable gain.
