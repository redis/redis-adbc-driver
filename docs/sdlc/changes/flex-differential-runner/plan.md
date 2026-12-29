# Implementation and verification plan

1. Extend pgdiff with paired Redis fixtures, reusable Search seeds, and a
   focused entry point for rerunning corpus files.
2. Run the same unmanaged predicates through the baseline driver on both
   backends and preserve the mismatching cases.
3. Extend explicit key discovery and verify the expected rows and index
   membership with the paired corpus and focused Go integration test.
4. Run the native ADBC validation suite against both backends, the pgdiff unit
   suite, and Go unit tests and vet. File Jira issues for new server failures.

See the [intent](intent.md), [specification](spec.md), and [validation](validation.md).
