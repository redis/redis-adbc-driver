# Plan and evidence

See [intent](intent.md) and [contract](spec.md).

1. Freeze current driver and module sources and provision two policy-compliant,
   tagged task-exclusive EC2 hosts with encrypted roots and termination fallback.
2. Implement independent wide/typed/top-K module capabilities and driver paths.
3. Exercise exact values, NULLs, ordering/ties, arithmetic errors, visibility,
   partial writes, ACLs, unsupported-module fallback and cancellation.
4. Build native ARM64 artifacts and run Software tests with effective 4× QPF.
5. Run matched A/B and unchanged-path controls, validate complete outputs,
   retain hashes/samples and select measured winners automatically in fastest.
6. Review, collect sanitized evidence, terminate both instances, verify root-volume
   and primary-network-interface deletion, and document remaining limits.

Completed: all three module/driver paths are implemented and selected automatically
by fastest for eligible inputs. The final comparison contains 384 timed trials
(336 measured / 48 discarded warmups) on two task-exclusive EC2 hosts with
verified active 4× QPF, matched TLS, indexes and effective AOF-always settings.

See the [full report](../../../../benchmarks/arrow-three-features/results/2026-12-14/README.md),
[summary](../../../../benchmarks/arrow-three-features/results/2026-12-14/summary.json)
and [verification](../../../../benchmarks/arrow-three-features/results/2026-12-14/verification.json).
Dense wide reads improved 1.35–1.88×, derived filtered top-K 5.26–19.43×,
and typed source inserts 1.02–1.08× on the final same-host comparison.
Sparse projections retain the old API; the residual 13-column control
regression (4.6%) is retained in the data and report.

Go unit tests and vet pass. Native ARM64 Rust locked tests pass (125 passed,
7 ignored); release/package checks pass. Twenty Software test groups/subtests
pass, including native/optional ACLs, primitive exactness and sliced buffers,
visibility, collisions, unknown outcomes, cancellation and acknowledged-tail
fallback. Three smoke trials validate old-module fallback, and three further
successful-path trials validate the delivered binary after normalizing the
module overflow response into an ADBC error with SQLSTATE 22003. The one-line
error-only delta is archived separately from the timed source; success paths
are unchanged. No uncertain source writes are replayed.

Both instances, their root volumes and primary interfaces were deleted after
complete evidence collection; the
final [cleanup receipt](../../../../benchmarks/arrow-three-features/results/2026-12-14/cleanup.json)
records termination and root-volume/primary-interface deletion checks.

PR preparation merged current main into both repositories. The original frozen
EC2 measurements remain labeled by their measured revisions; they do not claim
that the later main page-density/grouped-join changes were rebenchmarked. Go
unit/vet and module packaging are rechecked after integration. Internal module
source snapshots and prototype patches stay in the internal companion PR.

The subsequent main PR #1161 added typed HASH export during PR preparation. Its
existing capability position 36 is retained; the four new probes use positions
37–40, with independent-presence and truncation tests covering all five APIs.
Typed HASH export takes precedence over the wide binary alias, preserving main's
fastest path and avoiding a misleading wide-request metric on typed frames.
The companion module PR reuses main's shared streaming reader for HMGET.WIDE.

Conflict follow-up: main PR #1162 added exact DISTINCT after typed HASH export.
The merge preserves typed HASH at position 36 and exact DISTINCT at position 37;
wide HASH, typed insert, guarded typed insert and top-K now occupy positions
38–41. A 64-mask matrix exercises all six capabilities across nine full/truncated
reply lengths and verifies the complete request order. Frozen benchmark source
inventories are unchanged.
