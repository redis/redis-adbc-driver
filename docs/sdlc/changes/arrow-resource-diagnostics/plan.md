# Implementation plan

See [intent](intent.md), [spec](spec.md), and [validation](validation.md).

1. Capture bounded resource fields after successful source-insert negotiation.
2. Publish the latest observation through execution diagnostics atomics and JSON.
3. Exercise discovery with existing mocked Redis hooks and diagnostics file output;
   test sampling races and unchanged admission without a live Redis dependency.
4. Document units, scope, absence and refresh behavior in diagnostics and batching
   docs. Target the current driver only; no release backports.
5. Run focused race tests, the unit-only package suite, formatting and diff checks.
