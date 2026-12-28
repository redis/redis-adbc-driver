# Implementation and tests

1. Reproduce each backend difference and run each SQL statement on both
   verified Redis Software fixtures.
2. Reuse visible-row counting for temporary statistics and the existing
   application-index membership proof when TYPE is unavailable.
3. Record the managed TAG fallback before private publication, and carry the
   fact through rebased appends and rewrites. Check equality and LIKE with the
   original string values, including older segments and a named-index rebuild.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).
