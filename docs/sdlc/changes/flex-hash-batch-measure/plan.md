# Plan

See [intent](intent.md), [spec](spec.md) and [validation](validation.md).

1. Add the test-only gate `hashBatchFlexMeasurement` to
   `go/hash_batch_read.go`, and the opt-in
   `go/flex_hash_batch_measure_integration_test.go` (actions `load`, `scan`,
   `primitive`, `limits`; skipped unless `FBM_ACTION` is set).
2. Start a dedicated `flex-setup.sh` fixture (own Compose project, container
   name and ports; 16 GiB with 1 GiB RAM) and read back Flex v2, Search on
   disk, noeviction and active 4x QPF from the management API.
3. Build the Linux test binary (`GOOS=linux CGO_ENABLED=0 go test -c`) and run
   it through [fbm_measure.py](fbm_measure.py) in a container sharing the
   fixture's network namespace, so no published port or macOS network route
   is in the path.
4. Load `fbm_ram` (60,000 rows) and `fbm_flash` (900,000 rows).
5. Scans: narrow and wide queries, 1 and 32 workers, per-row and batch reads
   alternating A B B A A B, on both tables. Check each run's digest.
6. Primitives on `fbm_flash`: one call at a time over a cold 20,000-row range,
   then the same range again (now cached), for `HMGET` pipelines of 1,000 and
   128 rows and batch calls of 128 (narrow) and 38 (wide) rows, with the
   probe running.
7. Limits: the function on synthetic rows (128 × 107 fields; 20 MiB and
   7 MiB rows, cached and on flash).
8. Write [validation](validation.md) with the results and a recommendation;
   keep the gate and the measurement test so the evidence can be reproduced.
9. Only if batch reads are clearly faster and safe: a branch allowing them
   in Flex mode, updated `TestHashBatchEligibility` and
   `TestHashBatchSoftwareSQLVisibilityAndCorruption`, and
   `make -C go test-flex-uri` with exactly the known failures.
10. Unit-only pass, `gofmt`, `go vet`; remove the fixture.
