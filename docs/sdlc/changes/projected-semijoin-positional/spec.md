# Projected membership scan contract

- Keep the existing distinct-key threshold and bounded bitmap wire protocol.
  A qualifying first page can count integer keys directly and try the
  complete projected keyset before preparing batches for Search.
- Once every semi-join probe in the scan has a complete projected bitmap,
  skip preparing those batches and use the ordinary positional HMGET
  decoder where the scan supports it. Continue to evaluate the complete
  SQL residual on each row. NULL keys never match an equality lookup.
- An unresolved sibling or a correlated scalar probe still uses the
  original full-page preparation. Projection eligibility, snapshot pin
  checks and module refusal handling continue through the existing path.
- Set `REDIS_ARROW_SEGMENT_KEYSET_REUSE=0` for the previous strategy.
  Read `segment_semijoin_reused_pages` for pages that skip batch preparation
  with complete projected membership, and `segment_semijoin_positional_pages`
  for the subset that also uses the positional decoder.

[Intent](intent.md) · [Verification plan](plan.md)
