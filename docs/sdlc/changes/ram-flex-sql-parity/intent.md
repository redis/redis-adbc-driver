# Match SQL behavior across RAM and Flex

2026-12-28 · Baseline `e9ab20bc` · Requested by Albert Wong

- A temporary-table statistics query returned different counts on the two
  backends.
- A filtered unmanaged SELECT failed on Flex when its optional TYPE check
  received a command-wide permission refusal.
- A managed INSERT with UTF-8 text crossing the native TAG byte limit failed
  on Flex during index publication.

The same SQL should return the same results on both backends. See the
[specification](spec.md) and [plan](plan.md).
