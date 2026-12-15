# Contract

See [intent](intent.md) and [plan](plan.md).

Two fresh task-exclusive m7g.2xlarge hosts, shared AWS tenancy, identical encrypted
100-GiB gp3 roots. Database containers use CPUs 0–3 and 16 GiB; each local Linux
client uses CPUs 4–7 and 4 GiB. Both use hostname-verified TLS over a loopback
Docker published port. This topology avoids an interhost-network confound.

Use 10,000 deterministic rows and the existing 105-column fixture definition.
PostgreSQL uses a logged table, fsync/full_page_writes/synchronous_commit on;
Redis Software RAM uses one primary, no replica, AOF every write, verified active
4x QPF. PostgreSQL primary-key lookup matches Redis's inherent key dictionary;
secondary indexes are either absent on both or present before loading on all
fields (PostgreSQL B-trees; Redis Search NUMERIC/TAG). These provide comparable
query capabilities, not identical physical structures or uniqueness semantics.

Time serialization, transfer and durable acknowledgments with persistent clients,
then record Search visibility wait separately and inclusive readiness. Setup,
startup, fixture generation and complete independent result validation are outside
timing. Compare 1,000 and 10,000 rows/request group and typed/preencoded inputs.
COPY commits per group; HSET remains independently atomic per row. Do not claim
transaction equivalence. Retain one warmup plus seven measured trials per cell,
all failures, effective configuration and exact value validation.

The optional Arrow transport must retain existing managed mutation functions:
leases, ownership, exact row identities, ACL checks, directory registration,
import journal consumption and durable outcomes. Transport encoding cannot bypass
these checks, change stored bytes/NULL semantics, or replay an uncertain write.
Use a bounded, read-only module decoder from the existing function and preserve
native writes/replication. Native backend and ineligible batches retain the
existing path. Only advertise the optimization after a positive capability probe.

The implemented capability is `ARROW.HASHDECODE`: a read-only keyless bounded
IPC-to-field-array decoder, callable from Redis Functions. With backend `arrow`, explicit `adbc.redis.arrow_ingest=true`
selects it only with a positive appended capability reply, at least 32 rows,
at least eight fields, at most 128 fields and at most 512 KiB IPC. Unsupported
field names, duplicate fields, non-string stored images and larger payloads use
native framing before transmission. Missing/denied commands after discovery
fail without fallback or mutation replay. Only managed row-image functions use
this route; application-owned source writes keep their existing semantics.

The guarded Arrow IPC candidate passed safety tests but regressed the isolated
write phase by 6.6% (2.391 s versus 2.243 s median). Its implementation is archived
with driver artifacts in `benchmarks/copy-hset/prototypes/` and the module
patch in the internal module repository; production driver/module source was restored
to the pulled baselines. The option and decoder described here belong to that
reproducible experiment and are not added to the shipped API.
