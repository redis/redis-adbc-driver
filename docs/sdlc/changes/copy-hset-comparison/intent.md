# Bulk ingestion comparison and Arrow row transport

Date: 2026-12-14. Requestor: user in this chat. Status: native baseline complete; supplemental measurement and analysis in progress.

Explain PostgreSQL COPY versus Redis pipelined HSET using dedicated EC2 hosts,
matched server resources, TLS, durable acknowledgment, preexisting indexes and
steady-state timing. Preserve the existing README's historical measurements.
The user also authorizes driver/module changes to provide a COPY-like bulk path.
See [spec](spec.md) and [plan](plan.md). No issue or PR created yet.

The guarded Arrow IPC candidate passed safety tests but regressed the isolated
write phase by 6.6% (2.391 s versus 2.243 s median). Its implementation is archived
with driver artifacts in `benchmarks/copy-hset/prototypes/` and the module
patch in the internal module repository; production driver/module source was restored
to the pulled baselines. The option and decoder described here belong to that
reproducible experiment and are not added to the shipped API.
