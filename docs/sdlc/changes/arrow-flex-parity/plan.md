# Implementation and verification

- Share module command registrations across the RAM and Flex packages. Keep
  native ACL-checked HASH access and Flex write bounds.
- Enable the added paths after module capability discovery. Retain existing
  query fallbacks and Flex Search index restrictions.
- Verify active 4x QPF, Redis Search, and the storage tier on each dedicated
  Redis Software endpoint. Exercise module and driver paths with the package,
  then verify go-redis fallback on a module-free database. Check segment
  serialization with DUMP and RESTORE.
## Results

On dedicated Linux arm64 EC2 hosts, Redis Software 8.8 RAM and Flex v2 with
Search on disk both verified active 4x QPF and effective Search worker and
routing settings before tests. Each tier passed:

- `TestRedisModuleTierParity`, including Arrow IPC HASH writes, compute,
  segment projection after DUMP/RESTORE, and Arrow Search.
- `TestArrowStorageParity` and `TestDirectArrowBackend`, including packed
  HASH writes, compute and an equijoin, segment reduction, Search over HASH and
  JSON data, and managed, live, and unmanaged reads.
- Module-free go-redis fallback tests. RAM passed
  `TestAutoBackendWithoutArrowModule` and `TestDirectArrowBackendRequiresModule`.
  Flex passed `TestFlexAutoDetectOnFlex` and `TestFlexMode`.

A separate local Flex development run projected untouched segments after
observed flash reads. The full Go unit suite passed. No benchmark was run.

[Intent](intent.md) · [Specification](spec.md)
