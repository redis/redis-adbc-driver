# Verification plan

- Test signed projections and duplicated rows with exact independently
  calculated SQL on Redis Software with verified active 4× QPF.
- Confirm that another comparison operator keeps the driver witness path and
  that complete projection and retained-state receipts validate.
- Compare the native and cumulative existing paths on dedicated canonical
  Q21. Validate results, groups sent, rejected facts and full-fetch medians.

[Intent](intent.md) · [Specification](spec.md)

## PR #1007 merge repair — 2026-12-13

Requested by alberttwong; implemented by Codex. Merge the current
`albert/q21-outer-reduction` base (`389bdac25`) into the native witness branch.
Preserve the [intent](intent.md) and [specification](spec.md), native witness
receipts and gates, compact witness count fallback, and text-any join programs.
Keep separate native and compact accumulator arguments at every call site.
V7 discovery serves both native witnesses and text-any, with each feature's
existing prerequisites. Count text-any plans only when their program contains
text-any predicates, since native witnesses use the same V7 command.

Retain the SQL regression's ordinary, compact, and optional external-native
checks. Add a no-server capability regression for native V7 availability,
missing V5/V7, and truncated replies, independently of text-any's V6 prerequisite.
See [validation](validation.md) for actual checks and limitations.
