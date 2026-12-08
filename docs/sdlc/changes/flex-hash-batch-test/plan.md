# Plan

See [intent](intent.md), [spec](spec.md) and [validation](validation.md).

1. Condition the transport assertion on `!h.isFlex()`, with a comment naming
   `hashBatchEligible`.
2. `gofmt`, `go vet`, and the unit pass.
3. Run the test, and the other `TestHashBatch*` tests, on a Flex fixture.
4. The Software CI suites cover the unchanged non-Flex path.
