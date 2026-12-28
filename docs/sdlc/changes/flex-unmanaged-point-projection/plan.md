# Implementation and checks

1. Capture the full-HASH fetch with the existing buffered and streamed point
   read and DML regressions on Flex.
2. Connect the projection reader to the existing Flex membership scan and
   preserve the complete SQL residual.
3. Verify exact values, binary keys, NULL and missing rows, DML dependencies
   and Flex membership limits on verified Redis Software fixtures.

See the [intent](intent.md), [specification](spec.md) and
[validation](validation.md).
