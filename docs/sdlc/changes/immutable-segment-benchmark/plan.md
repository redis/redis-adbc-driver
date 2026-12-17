# Immutable segment benchmark plan

1. Add a segment mode to the standalone direct-copy profiler.
2. Verify the fixture's dictionary, widened integers, epoch days and
   microsecond timestamps through an IPC round trip.
3. Exercise the two cases against Redis Software and validate every field.
4. Compare matched durable EC2 results with unindexed HASH controls at each
   size, retaining route, storage and command-shape evidence.

Standalone Go tests and go vet passed. The ARM64 executable built successfully.
A verified Redis Software 4× QPF fixture returned matching values and digests
for both 1,000 and 10,000 records. The 10,000-row fixture used 8,192/1,808-row
SET.V3 pages and 4,096/4,096/1,808-row PROJECT slices. Local validation exercised
Redis through the fixture TLS endpoint and contributes no timing measurements.

[Intent](intent.md) · [Specification](spec.md)


Dedicated EC2 verification completed across two task-exclusive hosts with
verified Redis Software 4× QPF and direct physical-shard loopback connections.
The follow-up validated 100 cases and 800 operations across segments, HASH
writer controls, and live and unmanaged SQL source reads. At 10,000 rows,
segments loaded 5.20–6.42× faster and read 4.27–4.36× faster than direct
typed HASHes in this fixture. The benchmark results preserve the distinct
storage contracts, source versions, request shapes and direct route evidence.
[Follow-up report](../../../../benchmarks/direct-copy-arrow/follow-up/README.md)
