# Implementation and verification

- Share module command registrations across the RAM and Flex packages. Keep
  native ACL-checked HASH access and Flex write bounds.
- Enable the added paths after module capability discovery. Retain existing
  query fallbacks and Flex Search index restrictions.
- Verify active 4x QPF, Redis Search, and the storage tier on each dedicated
  Redis Software endpoint. Exercise module and driver paths with the package,
  then verify go-redis fallback on a module-free database. Check segment
  serialization with DUMP and RESTORE.
- Local development checks covered the Flex Arrow command families, segment
  DUMP/RESTORE and reads from flash. Targeted unit tests and the Go unit suite
  passed. Dedicated EC2 verification is tracked in the pull request.

[Intent](intent.md) · [Specification](spec.md)
