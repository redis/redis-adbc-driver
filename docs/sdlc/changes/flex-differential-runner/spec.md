# Differential runner and unmanaged key lookup contracts

- Run each trusted corpus file on two independently verified Redis Software
  fixtures. Use pgdiff normalization and reporting, generate isolated test
  schemas, and verify that the driver detects RAM and Flex correctly.
- Compare Arrow fields, ordered rows or duplicate-preserving bags, affected
  counts, SQLSTATE, and ADBC status. Report infrastructure failures separately
  from differences in SQL behavior.
- Allow equality ANY arrays and OR arms with a leading exact key equality to
  use Flex's existing explicit-key membership path. Keep the entire SQL
  predicate and the application's index membership rules, including FILTER.
- Limit explicit key candidates to 128 terms and 1 MiB per batch. An explicit
  lookup can prove a native INKEYS miss with at most 16,383 index documents.
  General scans retain the 4,095-document proof limit.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
