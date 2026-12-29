# Implementation and checks

1. Reproduce the live INSERT and equality SELECT on verified Redis Software RAM
   and Flex. Confirm the native TAG field failure and complete per-field counters.
2. Use those counters in the existing live source validation paths. Leave
   registration and index publication on the strict validator.
3. Run matching equality, point, count, and live partition SELECTs. Introduce an
   invalid numeric source field and confirm that SQL still rejects the mixed
   failure.
4. Run live registration, version and partition fencing tests alongside the
   native ADBC suites.

See the [intent](intent.md) and [specification](spec.md).
