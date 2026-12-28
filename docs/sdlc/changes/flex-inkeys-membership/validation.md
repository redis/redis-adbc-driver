# Validation

2026-12-28 · Redis Software with Redis 8.8.0. Both RAM and Flex v2 with Search
on disk used three shards and verified active 4× QPF, six Search workers,
`mnp` routing, and 32 connections.

- Flex native singleton INKEYS returned zero for four indexed HASHes. Their
  blob sizes were 7 MiB, 8 MiB minus 1 KiB, 8 MiB, and 9 MiB. SQL returned all
  five fixture rows in the full scan and all five individual point reads.
  The corresponding RAM commands matched all the keys directly.
- Focused integration coverage included filters and multiple prefixes,
  binary keys, missing and non-HASH keys, point-read DML, unmanaged retained
  partitions, live tables, and the write-side size limits. A Flex managed
  foreign-index refresh also recovered a 9 MiB HASH after a native miss.
  The unmanaged membership test now exercises its full filter and index
  identity assertions without the obsolete managed-mode refusal assertion.
- Unit coverage verifies that incomplete, warning-bearing, malformed,
  refused and over-budget proofs return errors before exposing the batch.
  It also checks duplicate document keys, wrong-type keys and cancellation.
- The final targeted run passed seven integration tests on RAM and thirteen
  on Flex, plus the four membership unit tests on each run. There were no
  skips or failures in either targeted run. The full Go unit suite with Redis
  endpoints unset, `go vet ./...`, the generated Redis Function inventory
  check, and `git diff --check` passed.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).
