# Implementation and verification

1. Extend the differential corpus and record the six mismatches on merged
   driver main with identical RAM and Flex fixture data.
2. Compose bounded key sets from typed constants, equality ANY and null-safe
   equality. Preserve SQL short-circuit behavior in composite predicates.
3. Run the differential corpus on both backends and check the expected rows.
   Exercise nullable guards, CHAR semantics and the combined term limit in Go.
4. Run the focused 16,383-document and full native ADBC suites on each backend.
   Check for a new server defect before filing a Jira issue.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).
