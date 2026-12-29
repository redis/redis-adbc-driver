# Unmanaged key predicate contracts

- For Flex unmanaged tables, restrict discovery to explicit key candidates
  when a top-level conjunct is an OR of byte-exact key equalities. This
  includes literal IN lists. Accept only literal or bound string values
  with byte-exact comparison semantics. Deduplicate candidates, skip NULL
  arms, and enforce registered prefix scope.
- Bound one candidate request to 128 terms and 1 MiB. Explicit batches
  can use the existing 16,383-document complete membership proof after a
  native miss. Scans keep the 4,095-document limit. Preserve application
  index membership checks, including FILTER, and recheck the original
  SQL predicate against the fetched HASHes.
- Do not use a single byte-addressed HASH lookup for unmanaged key
  comparisons with CHAR padding or other type-dependent equality.

See the [intent](intent.md) and [plan](plan.md).
