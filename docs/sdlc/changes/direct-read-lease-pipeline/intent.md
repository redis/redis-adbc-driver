# Direct-read lease checks in the row-read pipeline: intent

Date: 2026-12-09. Requestor: Albert Wong ("do the protocol change"), following the [point-stage attribution](../point-stage-attribution/intent.md). Author: Claude Code. Source: `51afd10e`. Status: implemented on a branch; no PR opened; human maintainer approval not inferred.

The stage attribution found that a single-segment managed point read makes 11 serial Redis round trips and that pin and lease round trips are about 45% of it. Three of them are standalone statement-lease checks: one before the direct row read, one after it, and the final check before results are exposed. The requestor asked to remove round trips without caching any lease, permission or metadata state.

This change sends the two checks around a managed direct row-ID read in the same pipeline as the newest segment's row read, in their existing order: lease check, row HMGET, lease check. Every check still reaches Redis and still runs on the server before and after the read. The final statement check, pin acquisition, metadata lookups, segment proofs, missing-row proofs and pin release are unchanged.

Out of scope: a result, plan or metadata cache; reusing a lease reply across statements or pages; new Redis Functions; shared read views, writers, strict partition reads, unmanaged, live and non-snapshot tables, and the batched FCALL_RO row reader. Those keep their current round trips.

See [specification](spec.md), [plan](plan.md) and [evidence](../../../../benchmarks/direct-read-lease-pipeline/README.md).

Review: pending; no PR opened.
