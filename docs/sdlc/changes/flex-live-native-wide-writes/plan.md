# Implementation and checks

1. Reproduce the same live SQL INSERT and UPDATE on RAM and Flex.
2. Use a watched single-key native write for eligible wide live SQL rows.
3. Verify readback, source TTL, unmapped fields, and concurrent writes.
4. Run the native ADBC suites and record the Lua limit in Jira.

See the [intent](intent.md) and [specification](spec.md).
