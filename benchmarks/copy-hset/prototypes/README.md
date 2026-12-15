# Rejected Arrow IPC transport experiment

The driver patch and internal module patch apply to the parent revisions and
hashes in [manifest.json](manifest.json). The module patch is retained in the
companion internal module repository under `benchmarks/copy-hset/prototypes/`,
not in this public driver checkout.
They are preserved for reproducing the experiment. They are not applied to the
production driver or module worktrees and introduce no shipped option or command.

The prototype added a bounded, keyless, read-only `ARROW.HASHDECODE` command and
an explicit `adbc.redis.arrow_ingest=true` option. Existing managed write functions
retained all ownership, lease, row identity, ACL, directory, import, publication
and durable-outcome checks. Input was never replayed after an uncertain mutation.
Malformed inputs, exact binary values, sparse omissions, BindStream, replacement,
private publication, and lost-reply resolution passed the targeted Software tests.

The controlled staged-write phase used the same direct client and native write
function for both arms. With 10,000 rows and 105 public fields plus row ID, the
seven-run median was 2.243 s with established framing and 2.391 s with IPC, a
6.6% slowdown in this environment. Setup, validation and publication were outside
that clock. This result does not establish a useful default optimization.

The Rust builder normalized source with `cargo fmt --all` using Rust 1.100.1,
then ran locked tests and a release build. The module's experimental version was
0.11.0 to distinguish its package from the earlier 0.10.0 artifact on the same
owned node. It was never published as a release. Applying the patches in fresh
checkouts and repeating that normalization reconstructs the source used to build.

The experiment preserves native HSET propagation, so compact IPC does not reduce
AOF field-name repetition. Existing upstream HINSERT and Redis MULTI/EXEC are
measured separately to distinguish client encoding from durable batch boundaries.

The [normalized source inventory](../results/2026-12-14/module-normalized-source-sha256.json)
records SHA-256 hashes of the Rust build inputs.
