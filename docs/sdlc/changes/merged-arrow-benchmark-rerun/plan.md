# Plan and evidence

See [intent](intent.md) and [contract](spec.md).

1. Pull both main branches, pin revisions, confirm merged PR ancestry. Complete.
2. Verify current company policy declaration, provision tagged exclusive hosts,
   verify ownership, roots/interfaces and termination fallback. Complete.
3. Set up Software with `make -C go redis-up`; build pinned native ARM64 driver
   and module plus the frozen original baseline. Complete.
4. Verify loaded library hashes and active 4× QPF; run Software correctness and
   path smoke checks before timing. Complete on both hosts.
5. Execute shuffled paired comparisons and a second-host merged-pair replicate. Complete.
6. Collect and audit all results, update README, record limits and cost estimate. Complete.
7. Terminate both hosts and verify root-volume/interface deletion. Complete.

Historical baseline: driver `3538ccb4a54e6349f726308f52379b886e68ebe8` plus
its frozen automatic transaction-batching patch, module
`d109dfbea6a12ff922a21add87cf27754fa74e1a`. The same public-API workload tests
from the pulled driver are compiled into both binaries. This comparison measures
the merged stack, including intervening page-density and typed-export work;
it does not isolate individual features added in #1163 alone.

The user requested another pull before timing. Driver main advanced from
`48a10c12` to `05ba0ebcb2ce46d914dff59d658ded866a0ddf34` (merged fastest-default
audit); the module stayed at `91af3670`. Both driver binaries were rebuilt at
that pinned head before the first timed sample. No driver/module source patches
or formatting rewrites are applied to the merged builds.

Both native ARM64 builds passed locked Rust tests (merged: 139 passed, 8 ignored;
original module: 120 passed, 7 ignored), release compilation and package inventory
checks. The two Software fixtures each passed 20 targeted groups/subtests under
verified active 4× QPF. Local merged-driver unit tests and vet also pass.

All 360 trials completed: 315 measured and 45 discarded warmups, plus three
separate correctness/path smoke trials. The reporter audits exact trial matrices,
source/controller/binary identities, loaded-library equality, effective 4× QPF,
AOF-always, indexing, execution paths and complete result validation. See
[results](../../../../benchmarks/arrow-three-features/results/2026-12-15-merged/README.md)
and [validation](validation.md). Both hosts, both roots and both primary network
interfaces were verified deleted; aggregate compute-only estimate is $0.275
(excludes storage/network/tax/credits).
