# Redis and go-redis opportunities

Assessment: 2026-12-07 against go-redis v9.24.0 in `go/go.mod` and the
Software 8.8 benchmark. These are candidates, not measured speedups.

| Priority | Capability | Fit and implementation boundary |
|---|---|---|
| Current | Bounded `FCALL_RO` projected HASH batches (#871) | Amortize field names, wire command framing and client command objects across published immutable rows. Keep exact strings, pin/visibility proofs, ACLs and bounded replies. The fixed-version EC2 experiment reduced commands but regressed query time; keep opt-in and prioritize byte/representation reduction. |
| Next | Pipeline pool and buffer tuning | The driver already copies these go-redis options and uses explicit pipelines; it does not select a workload-specific profile. Measure pool fallback, socket bytes, allocations and throughput across bounded buffer/pool settings under an equal memory budget. Larger buffers may waste memory per connection. |
| Next | Selective client-side caching | The driver copies cache configuration fields but leaves them unset. Candidate: bounded immutable table/schema descriptors and repeated small lookups keyed by their physical generation. Preserve server-backed pin, lease, permission, ownership, publication and recovery checks; never use cached state as their proof. Ordinary pipelines and script-based commands are ineligible, so this is not a drop-in acceleration for bulk scans. |
| Evaluate | Full-duplex automatic pipelining | Available in the current dependency but not enabled. Could combine independent concurrent small reads. Existing bulk HMGET paths already pipeline explicitly. Audit context cancellation, connection interruption, NoRetry and composed-error handling before enabling it; shared long-lived duplex sockets conflict with assumptions in the per-execution socket owner. |
| Next diagnostics | `FT.PROFILE` | Add query-operator/time/counter attribution where a Search query is used, separating server execution from pool wait, transport and Go decoding. Keep raw profile expressions private. It cannot explain time spent in native HASH reads or driver joins by itself. |
| Separate version experiment | Redis 8.10 CompactHash | Shared field names may fit our one-HASH-per-row layout and reduce memory; verify support in the selected Software release first. Compare memory, load and query costs with identical driver/data, separately from #871. Do not describe this as active on Software 8.8. |
| Maintenance | go-redis v9.24.1 | Patch release includes parser allocation hardening and fixes. Evaluate and run compatibility/regression checks separately from the fixed-dependency benchmark. This is not evidence of an analytical query speedup. |

`database.go` already requires RESP3 and copies maintenance-notification options;
go-redis defaults Smart Client Handoffs to auto when available. Test the driver's
maintenance/cancellation lifecycle before claiming full handoff support. RESP3,
pipelining, Search cursors, selective pushdown and 4x QPF are already in use.
`FT.AGGREGATE COLLECT` is useful for group collections, but does not substitute
for the driver's exact decimal partial aggregation.

Official references, checked for this assessment:

- [go-redis production pool/buffer guidance](https://redis.io/docs/latest/develop/clients/go/produsage/)
- [Client caching, eligibility, tracking and handoffs](https://redis.io/docs/latest/develop/clients/go/connect/)
- [Automatic pipelining](https://redis.io/docs/latest/develop/clients/go/autopipeline/)
- [go-redis releases](https://github.com/redis/go-redis/releases)
- [FCALL_RO](https://redis.io/docs/latest/commands/fcall_ro/)
- [FT.PROFILE](https://redis.io/docs/latest/commands/ft.profile/)
- [HASH data types](https://redis.io/docs/latest/manual/data-types/hashes/)
- [FT.AGGREGATE](https://redis.io/docs/latest/commands/ft.aggregate/)
