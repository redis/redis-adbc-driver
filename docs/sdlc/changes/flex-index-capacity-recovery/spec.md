# Managed index capacity recovery contract

- After workspace admission, a direct native write-buffer capacity refusal
  during private index creation permits at most eight reclamation steps
  within one second, subject to the statement's own deadline.
- Reuse snapshot reclamation and its atomic reference checks. Retry just
  `FT.CREATE` once after a confirmed index drop, using the same private
  index name and the original admission fences.
- Preserve SQLSTATE 53000 when Search still refuses capacity. Transport
  failures and wrapped replies do not authorize a retry. Active, pinned,
  and application indexes remain outside reclamation.

See the [intent](intent.md) and [plan](plan.md).
