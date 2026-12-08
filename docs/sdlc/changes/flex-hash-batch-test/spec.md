# Spec

See [intent](intent.md), [plan](plan.md) and [validation](validation.md).

## Test

In `go/hash_batch_read_integration_test.go`,
`TestHashBatchSoftwareSQLVisibilityAndCorruption` fails on a zero
`redis_fcall_ro_commands` diagnostic count only when the harness connection is
not in Flex mode (`h.isFlex()`). Every other step and assertion is unchanged,
in both modes:
- the visibility and exact-decimal checks of the SQL read;
- the single diagnostic execution file;
- the refusal of a missing or identity-corrupted winning row image.

## Risks

- A Flex build that started batching would no longer be caught by this
  assertion; `TestHashBatchEligibility` covers the Flex refusal as a unit test.
