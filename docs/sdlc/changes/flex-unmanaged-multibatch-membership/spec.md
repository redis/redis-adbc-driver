# Explicit key batching contract

- Admit at most 512 explicit literal terms and 1 MiB of key requests.
  Bound each INKEYS and TYPE pipeline to 128 commands and the existing
  request-byte budget. The bounded speculative subquery reads keep
  their existing row limit.
- Resolve the remaining misses with one complete application-index key
  list of at most 16,383 documents before returning a result page. Use
  the index's prefixes and FILTER and evaluate the full SQL predicate
  on the fetched rows.
- Keep the 4,095-document proof limit for source scans. A partial or
  inconsistent proof fails the explicit lookup.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
