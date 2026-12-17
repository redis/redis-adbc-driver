# Presence-aware source projections

The direct-shard COPY profiling found that live and unmanaged SQL scans
decoded a separate Arrow IPC stream for each HASH. This change batches the
required fields and row presence with a single IPC reply for colocated keys.

See [the original profiling report](../../../../benchmarks/direct-copy-arrow/profiling/README.md).
