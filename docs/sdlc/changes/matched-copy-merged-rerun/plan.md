# Plan

See [intent](intent.md) and [contract](spec.md).

1. Pull/pin merged repositories and verify valid policy declaration. Complete.
2. Provision two creation-tagged task-exclusive hosts with encrypted roots and
   six-hour termination fallback. Complete.
3. Configure matched fixtures; build merged driver/module and run correctness
   checks with active verified 4× QPF. Complete.
4. Freeze and execute shuffled seven-repeat matrix with exact validation. Complete.
5. Audit settings, sample counts, path/fixture identities and negative results. Complete.
6. Update README and archive sanitized source, samples and resource receipts. Complete.
7. Terminate instances and verify root-volume/interface deletion. Complete.

The existing policy declaration was validated at provision time without changing
its timestamp (17.6 hours old, within the validator's 24-hour limit). Policy
reference, approved team list and creation ownership values remain private.

The exact merged ARM64 build passed 139 Rust tests (8 ignored), locked release
compilation and package checks. Driver unit suite/vet passed; 20 targeted
Software groups/subtests passed under verified active 4× QPF. Native loaded DSO
matches the package by SHA-256. Final preflight validates all six paths; Arrow
uses HINSERT.TYPED.IF, native ADBC uses MULTI/EXEC, and raw paths are isolated
from idle driver background activity. A preflight CA configuration failure was
corrected with the explicit driver CA option before the matrix; verification
was never disabled. Initial preflights and their source are retained separately.

All 144 matrix trials completed: 126 measured and 18 discarded warmups; each
of 18 cells has seven measured repeats. All exact-value/type checks passed.
The reporter verifies settings, counts, hashes, indexes, isolation and actual
command paths. Final smoke trials (six) and initial preflights remain separate.
Main README and [detailed report](../../../../benchmarks/copy-hset/results/2026-12-15-merged/README.md)
include every batch size and both acknowledgment/readiness clocks. Both instances,
both roots and both primary interfaces are verified deleted. See
[validation](validation.md).
