# Managed foreign indexes on Flex — specification

2026-12-28 · Baseline `ecfcd48b`

- Support open, reference and existing discovery modes and explicit refresh for
  managed Flex connections. Authorized capture publishes independently owned
  copies. Restricted connections can read copies already published to them.
- Use the bounded source capture and import journal shared with RAM. Preserve
  application Search membership, filters and overlapping prefixes. Abort on
  incomplete results, uncertain large-HASH misses and source layout changes.
  A failed refresh leaves the previously committed copy visible.
- Preserve exact original key bytes in the private HASH. Flex omits the
  provenance TAG attribute and evaluates `__key` using the HASH. RAM retains
  its existing TAG policy. The copied public columns follow the native private
  index policy.

See the [intent](intent.md) and the [plan](plan.md).
