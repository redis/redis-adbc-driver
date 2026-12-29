# Wide managed SQL row writes on Flex

Baseline `30fcc243` (merged #1236) · Requested by Albert Wong

Managed INSERT, UPDATE and matched MERGE can carry row images that fit the
RAM driver's 64 MiB packet ceiling and exceed Flex's 24 MiB call ceiling.
Preserve SQL results with a bounded alternative to passing the full image
to Lua.

See the [specification](spec.md), [plan](plan.md), and [validation](validation.md).
The native Lua limit is tracked in
[MOD-22441](https://redislabs.atlassian.net/browse/MOD-22441).
