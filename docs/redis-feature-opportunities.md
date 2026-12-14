# Redis and go-redis opportunities

Assessment: 2026-12-07 against go-redis v9.24.0 in `go/go.mod` and the
Software 8.8 benchmark. Candidate features are hypotheses unless a linked study
supplies measurements; allocation reductions do not imply query speedups.

| Priority | Capability | Fit and implementation boundary |
|---|---|---|
| Current | Bounded `FCALL_RO` projected HASH batches (#871) | Amortize field names, wire command framing and client command objects across published immutable rows. Keep exact strings, pin/visibility proofs, ACLs and bounded replies. The fixed-version EC2 experiment reduced commands but regressed query time; keep opt-in and prioritize byte/representation reduction. |
| Implemented; allocation benefit measured | Broader raw RESP decoding | [PR #882](https://github.com/redis/redis-adbc-driver/pull/882) uses `RawWriteToCmd` and a cursor-owned buffer for eligible immutable managed aggregate cursors. Direct decoding preserves exact strings, list cardinality, attributes, warnings, cleanup and no replay. Buffers retain at most 16 MiB per cursor and release on Close/error. Repeated EC2 Q1 profiles allocate about 16% fewer bytes; native suite sums remain slightly above baseline. Flex, live and nonidentity list-alias paths keep existing behavior. The [full study](../benchmarks/olap-release/results/managed-raw-sf01-ec2-2026-12-07/README.md) retains failed intermediate designs. Positional/typed consumers remain future work. |
| Next | Pipeline pool and buffer tuning | The driver already copies these go-redis options and uses explicit pipelines; it does not select a workload-specific profile. Measure pool fallback, socket bytes, allocations and throughput across bounded buffer/pool settings under an equal memory budget. Larger buffers may waste memory per connection. |
| Next | Selective client-side caching | The driver copies cache configuration fields but leaves them unset. Candidate: bounded immutable table/schema descriptors and repeated small lookups keyed by their physical generation. Preserve server-backed pin, lease, permission, ownership, publication and recovery checks; never use cached state as their proof. Ordinary pipelines and script-based commands are ineligible, so this is not a drop-in acceleration for bulk scans. A [2026-12-09 stage attribution](../benchmarks/point-stage-attribution/README.md) puts the descriptor lookup chain at 3 of 11 round trips, 17–18% of a single-segment managed point read from a Linux client beside a local Software fixture; that bounds a descriptor cache's saving on a hit. Pin and lease round trips, about 45%, stay uncached. |
| Evaluate | Full-duplex automatic pipelining | Available in the current dependency but not enabled. Could combine independent concurrent small reads over higher-latency links; Redis documents that explicit pipelines are generally faster and full-duplex is usually slower on loopback. Existing bulk HMGET paths already pipeline explicitly. Audit context cancellation, connection interruption, NoRetry and composed-error handling before enabling it; shared long-lived duplex sockets conflict with assumptions in the per-execution socket owner. |
| Next diagnostics | `FT.PROFILE` | Add query-operator/time/counter attribution where a Search query is used, separating server execution from pool wait, transport and Go decoding. Keep raw profile expressions private. It cannot explain time spent in native HASH reads or driver joins by itself. |
| Separate version experiment | Redis 8.10 CompactHash | Shared field names may fit our one-HASH-per-row layout and reduce memory; verify support in the selected Software release first. Compare memory, load and query costs with identical driver/data, separately from #871. Do not describe this as active on Software 8.8. |
| Maintenance | go-redis v9.24.1 | Patch release includes parser allocation hardening and fixes. Evaluate and run compatibility/regression checks separately from the fixed-dependency benchmark. This is not evidence of an analytical query speedup. |

`database.go` already requires RESP3 and copies maintenance-notification options;
go-redis defaults Smart Client Handoffs to auto when available. Test the driver's
maintenance/cancellation lifecycle before claiming full handoff support. RESP3,
pipelining, Search cursors, selective pushdown and 4x QPF are already in use.
[HIMPORT](https://redis.io/docs/latest/commands/himport/) is another Redis 8.10
feature for bulk loading shared-field HASHes, but the current
[client guide](https://redis.io/docs/latest/develop/clients/redis-py/queryjson/)
explicitly says Redis Software and Redis Cloud do not support it. It is not a
candidate for this Software benchmark.
`FT.AGGREGATE COLLECT` is useful for group collections, but does not substitute
for the driver's exact decimal partial aggregation.

Official references, checked for this assessment:

- [Pinned RawCmd API source](https://github.com/redis/go-redis/blob/v9.24.0/command.go#L1182) and [existing driver use](../go/unmanaged_key_cursor.go)
- [go-redis production pool/buffer guidance](https://redis.io/docs/latest/develop/clients/go/produsage/)
- [Client caching, eligibility, tracking and handoffs](https://redis.io/docs/latest/develop/clients/go/connect/)
- [Automatic pipelining](https://redis.io/docs/latest/develop/clients/go/autopipeline/)
- [go-redis releases](https://github.com/redis/go-redis/releases)
- [FCALL_RO](https://redis.io/docs/latest/commands/fcall_ro/)
- [FT.PROFILE](https://redis.io/docs/latest/commands/ft.profile/)
- [HASH data types](https://redis.io/docs/latest/develop/data-types/hashes/)
- [FT.AGGREGATE](https://redis.io/docs/latest/commands/ft.aggregate/)
