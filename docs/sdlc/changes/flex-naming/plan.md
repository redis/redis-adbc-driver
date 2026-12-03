# Plan

2026-12-03; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. Find every "stopgap" use; separate current text from dated records.
2. `git mv` the guide and `go/flex_stopgap_test.go`; rewrite every link to the
   guide, including those in dated records and issue drafts.
3. Reword current docs, instructions, Go comments, the refusal text, test
   assertions on it, the test name, and the ClickBench storage option.
4. Check links and anchors, `gofmt`/`go vet`, the unit-only Go pass, the
   ClickBench helper tests, and focused Flex tests on the Software Flex test
   database.
