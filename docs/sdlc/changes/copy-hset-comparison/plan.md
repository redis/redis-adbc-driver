# Plan and evidence

See [intent](intent.md) and [spec](spec.md).

1. Verify current private provisioning policy, authorized team and AWS access.
2. Provision two tagged task-exclusive hosts with encrypted roots and termination fallback.
3. Smoke-test harness, run native baseline, verify full values and collect sanitized evidence.
4. Add a bounded Arrow decoder to the module and use it inside guarded managed row writes.
5. Test malformed/binary/sparse inputs, boundaries, ACLs, publication and uncertain outcomes.
6. Build ARM64 artifacts, run candidate on Redis Software with verified active 4x QPF;
   retain matched native and PostgreSQL controls. Report measured limits honestly.
7. Collect results, verify cleanup of owned instances/volumes, document cost and review.

Operational state, credentials, internal policy references and AWS identifiers
are outside Git in owner-only temporary storage. 352 native/supplemental trials completed and passed exact-value validation.
Seven report-audit tests passed. Local production Go unit suites passed.

The requested pull advanced the driver baseline to `3538ccb4` and the module to
`d109dfb`. Native COPY/HSET measurements remain frozen on their original source.
The newer module provides HINSERT; supplemental controls include it and
MULTI/EXEC. The guarded Arrow transport is explicitly opt-in through
`adbc.redis.arrow_ingest=true` (default false), preserving existing restricted
ACL clients and read-only connections. A separate COPY/WAL diagnostic and
[source analysis](../../../../benchmarks/copy-hset/postgresql-copy-execution.md)
record the observed cost of commit granularity.

The guarded Arrow IPC candidate passed safety tests but regressed the isolated
write phase by 6.6% (2.391 s versus 2.243 s median). Its implementation is archived
with driver artifacts in `benchmarks/copy-hset/prototypes/` and the module
patch in the internal module repository; production driver/module source was restored
to the pulled baselines. The option and decoder described here belong to that
reproducible experiment and are not added to the shipped API.

Final collection validated both process/container recoveries. Both owned EC2
instances were terminated; both root volumes and primary network interfaces
were confirmed absent. Sanitized cleanup and compute estimate are in
`benchmarks/copy-hset/results/2026-12-14/cleanup.json`. Production checkouts remain
clean; archived patches pass `git apply --check` against their parent revisions.
