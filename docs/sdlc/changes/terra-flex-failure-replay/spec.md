# Replay contract

- The live re-registration and native Arrow profile cases select the server's supported Flex mode through normal driver discovery.
- The single-row native packet test uses the driver's connection transport budget and retains both the exact-size success and one-byte-over refusal assertions.
- Cluster admission, rekey, and publication-race fixtures have separate setup and completion budgets where remote round trips exhausted the original standalone budget. They still verify waiting, completion status, result equality, and absence of replay.
- Connection close limits the compactor drain and join to the caller's deadline. The compactor can release its lease and close its separately owned pool after the caller returns.
- Background compaction on Cluster API Redis uses a five-second step budget for routing, catalog validation and publication. The batch and lease limits still apply to each step.
- The 100,001-row compaction test uses the driver transport and allows up to 35 minutes for the complete job on a cluster. It keeps its two-minute standalone budget and checks the full copy count, the 64-row batch limit, and SQL results before and after a subsequent update.
- The mixed-owner delete reaches the driver and server fences as one command. The test checks each physical row before deletion, after each ownership refusal and during reclamation.
- The Substrait retention fixture uses larger Arrow batches on remote clusters and runs a reclamation step while the reader is pinned. It completes repeated reclamation after exhaustion. The compaction case stages the update and compactor output before opening the reader, then publishes both while it holds the original pin. All cases keep the complete result and the runtime's 30-second deadline.
- A managed read sends the directory checks for up to 256 missing row images in one pipeline. Every image still requires exact native proof of absence before the driver reads an older segment. The pipeline remains non-retrying. Published images require count and membership checks, and private images require membership checks. All profiles use the batched path.
- Managed `AdoptHashes` honors the configured database statement timeout for capture and publication. It retains the 15-minute default and any earlier caller deadline. The extended cluster fixture allows one hour for the original 200,001-row capture and publication.

[Intent](intent.md) · [Plan](plan.md) · [Validation](validation.md)
