# Live source validation contract

- A registered Flex live table may use its existing HASH read path when
  the index is ready, its full definition matches, and FT.INFO accounts
  for all failures as TAG indexing failures on distinct TAG attributes.
- Apply that check during normal SQL reads, point reads, and live HASH
  partition setup and reading. Continue to enforce registration identity
  and source permissions.
- Keep native index creation and publication checks strict. Missing failure
  details, non-TAG errors, out-of-date index definitions, and application
  index membership continue to use their existing checks.

See the [intent](intent.md) and [plan](plan.md).
