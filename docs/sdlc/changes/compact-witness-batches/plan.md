# Verification plan

- Compare streamed and buffered decoding, ordered validation and binary
  search on fragmented input, signed keys, sparse replies and invalid
  records. Check that narrowed commands fit the pipeline byte bound.
- Re-run projected witness SQL on Redis Software, preserving exact
  results and authorization fallback.
- Measure the combined witness gates on canonical Q21 with exact
  result checks and receipts on dedicated EC2.

[Intent](intent.md) · [Specification](spec.md)
