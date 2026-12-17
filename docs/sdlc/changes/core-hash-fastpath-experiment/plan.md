# Verification

1. Build baseline Redis 8.8.0 and the candidate under the same compiler flags.
2. Run native HASH regression tests, typed Arrow byte-for-byte validation,
   path eligibility proof and AOF restart. Verify native and ADBC shared keys
   with the same Search and Arrow modules.
3. Run the EC2 cases in opposite orders across the two hosts. Compare 100
   evenly spaced native HASH samples and a separate 500 GET/s pressure case.
4. Verify installed binaries, direct listener ownership, typed request counts,
   complete row digests and evidence checksums.

The paired EC2 run validated 160 operations, including 140 measured
operations. The neighbor GET harness passed race tests and vet. Both Redis
Open Source builds and the stock Redis Software 4× QPF control passed
shared-key compatibility. The benchmark report records the measured effect
both with and without secondary indexes and separates quiet and pressured load
timing. [Report](../../../../benchmarks/direct-copy-arrow/core-fastpath/README.md)

[Intent](intent.md) · [Specification](spec.md)
