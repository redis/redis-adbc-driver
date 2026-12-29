# Flex scan membership proof

- A regular unmanaged SQL scan starts with the existing source SCAN
  and singleton INKEYS checks. If an unresolved miss requires
  a proof of 4,096–16,383 documents, verify a complete warning-free
  inventory from the same application index.
- Switch the rest of the enumeration to that inventory. Keep only
  keys in scope and deduplicate against previously returned keys
  and duplicate index documents. Keep fetching live HASH values and
  checking source identity and catalog validity.
- Keep the existing smaller per-page bound for partition scans
  and retained captures. Keep refusing oversize, incomplete, and
  malformed proofs rather than returning partial membership.

See the [intent](intent.md), [plan](plan.md), and [validation](validation.md).
