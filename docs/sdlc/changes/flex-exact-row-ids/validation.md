# Validation

2026-12-28 · Redis Software RAM and Flex v2 with Search on disk, Redis 8.8.0.
Both fixtures had three shards and verified active 4× QPF, six Search
workers, `mnp` routing and 32 connections.

- On `c7e3ee58`, the Flex SQL regression received `NotImplemented` with
  SQLSTATE `0A000` when an INSERT would allocate row ID 2^53 + 1.
- On each backend, five integration tests and one unit test passed, including
  both cases of interleaved parallel append. The SQL regression verified exact
  comparisons, aggregation, UPDATE and DELETE across 2^53. It also inserted and
  queried the largest positive signed 64-bit ID, verified overflow refusal, and
  checked that the published rows were still intact. The pinned-counter test
  verified that a refused allocation did not advance the counter.
- The sparse-window regression exercised a counter just below 2^53 and the
  maximum signed 64-bit counter. Both use the existing complete count path.
- The Go unit suite with Redis endpoints unset, `go vet ./...`, the generated
  Redis Function inventory check, and `git diff --check` passed.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).
